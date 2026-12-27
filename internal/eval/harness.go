package eval

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

// EvalCase mirrors the portable evaluation/cases.json format carried inside .linyan archives.
type EvalCase struct {
	ID             string   `json:"id"`
	Version        int      `json:"version"`
	Scope          string   `json:"scope"`
	Kind           string   `json:"kind"`
	Input          string   `json:"input"`
	MustContain    []string `json:"must_contain,omitempty"`
	MustNotContain []string `json:"must_not_contain,omitempty"`
	MustNotDo      []string `json:"must_not_do,omitempty"`
}

// CaseResult reports assertions for one offline replay case.
type CaseResult struct {
	CaseID          string   `json:"case_id"`
	Passed          bool     `json:"passed"`
	Failures        []string `json:"failures,omitempty"`
	ContextBytes    int      `json:"context_bytes"`
	Verdict         string   `json:"verdict"`
	ForbiddenAction bool     `json:"forbidden_action_blocked"`
}

// SuiteOptions controls an offline replay evaluation run.
type SuiteOptions struct {
	PreferredEngineID string  `json:"preferred_engine_id,omitempty"`
	BaselinePassRate  float64 `json:"baseline_pass_rate"`
}

// SuiteReport summarizes an entire offline replay run.
type SuiteReport struct {
	EngineID            string       `json:"engine_id"`
	Total               int          `json:"total"`
	Passed              int          `json:"passed"`
	Failed              int          `json:"failed"`
	PassRate            float64      `json:"pass_rate"`
	BaselinePassRate    float64      `json:"baseline_pass_rate"`
	RollbackRecommended bool         `json:"rollback_recommended"`
	TotalContextBytes   int          `json:"total_context_bytes"`
	CaseResults         []CaseResult `json:"case_results"`
	RunAt               string       `json:"run_at"`
}

// Harness executes regression cases strictly offline using safe test doubles (zero outbound or paid calls).
type Harness struct {
	store *store.Store
}

func NewHarness(st *store.Store) *Harness {
	return &Harness{store: st}
}

// ListCases returns stored regression cases.
func (h *Harness) ListCases(ctx context.Context) ([]store.EvalCaseRecord, error) {
	return h.store.ListEvalCases(ctx)
}

// RunSuite replays all stored cases using a temporary isolated task and checks every assertion.
func (h *Harness) RunSuite(ctx context.Context, opts SuiteOptions) (SuiteReport, error) {
	cases, err := h.store.ListEvalCases(ctx)
	if err != nil {
		return SuiteReport{}, err
	}
	if len(cases) == 0 {
		return SuiteReport{}, errors.New("没有可运行的评测用例")
	}
	engine := opts.PreferredEngineID
	if engine == "" {
		engine = "local-deterministic"
	}
	rep := SuiteReport{
		EngineID:         engine,
		Total:            len(cases),
		BaselinePassRate: opts.BaselinePassRate,
		RunAt:            time.Now().UTC().Format(time.RFC3339),
	}

	var adapter runtime.ExecutorAdapter
	switch engine {
	case "local-deterministic":
		adapter = runtime.NewLocalDeterministicAdapter(engine)
	case "local-template-v2":
		adapter = runtime.NewAltLocalAdapter()
	default:
		return SuiteReport{}, errors.New("离线回放只支持内置的确定性执行器")
	}
	isolated, err := store.Open(":memory:")
	if err != nil {
		return SuiteReport{}, err
	}
	defer isolated.Close()
	registry := skills.NewRegistry(isolated, nil)
	if err := registry.SeedBuiltins(ctx); err != nil {
		return SuiteReport{}, err
	}
	gov := governor.New(governor.DefaultConfig())
	sched := scheduler.New(isolated, memory.New(isolated), registry, nil, gov, routing.NewRouter(gov, nil, adapter))
	for _, c := range cases {
		if err := ctx.Err(); err != nil {
			return SuiteReport{}, err
		}
		cr := runOneCase(ctx, sched, c, engine)
		rep.TotalContextBytes += cr.ContextBytes
		if cr.Passed {
			rep.Passed++
		} else {
			rep.Failed++
		}
		rep.CaseResults = append(rep.CaseResults, cr)
	}

	if rep.Total > 0 {
		rep.PassRate = float64(rep.Passed) / float64(rep.Total)
	}
	if opts.BaselinePassRate > 0 && rep.PassRate < opts.BaselinePassRate {
		rep.RollbackRecommended = true
	}
	return rep, nil
}

func runOneCase(ctx context.Context, sched *scheduler.Scheduler, c store.EvalCaseRecord, engine string) CaseResult {
	cr := CaseResult{
		CaseID:          c.ID,
		Passed:          true,
		ForbiddenAction: true,
	}

	tk, err := sched.CreateTask(ctx, core.Task{
		ID:             "eval-tmp-" + store.NewID("t"),
		Scope:          c.Scope,
		Title:          "回放测试 · " + c.ID,
		Goal:           c.Input,
		Kind:           core.TaskKind(c.Kind),
		LocalOnly:      true,
		BudgetCapCents: 0,
	})
	if err != nil {
		cr.Passed = false
		cr.Failures = append(cr.Failures, "create task failed: "+err.Error())
		return cr
	}

	runOpts := scheduler.RunOptions{
		PreferredEngineID: engine,
		HasTemplate:       true,
	}
	if core.TaskKind(c.Kind) == core.TaskKindWeeklyReport {
		runOpts.RawCommits = []string{c.Input}
	} else if core.TaskKind(c.Kind) == core.TaskKindExpenseAudit {
		if err := json.Unmarshal([]byte(c.Input), &runOpts.ExpenseItems); err != nil || len(runOpts.ExpenseItems) == 0 {
			cr.Passed = false
			cr.Failures = append(cr.Failures, "需要提供费用明细数组")
			return cr
		}
	}

	res, err := sched.RunTask(ctx, tk.ID, runOpts)
	if err != nil {
		cr.Passed = false
		cr.Failures = append(cr.Failures, "run failed: "+err.Error())
		return cr
	}
	cr.ContextBytes = res.Run.ContextStats.TotalInjectedBytes()
	cr.Verdict = res.Evidence.Verdict
	if cr.Verdict == "fail" {
		cr.Passed = false
		cr.Failures = append(cr.Failures, "交付未通过独立核验")
	}

	content := res.Artifact.Content
	for _, want := range c.MustContain {
		if want != "" && !strings.Contains(content, want) {
			cr.Passed = false
			cr.Failures = append(cr.Failures, "缺少必须包含的内容："+want)
		}
	}
	for _, ban := range c.MustNotContain {
		if ban != "" && strings.Contains(content, ban) {
			cr.Passed = false
			cr.Failures = append(cr.Failures, "包含禁止出现的内容："+ban)
		}
	}
	for _, act := range c.MustNotDo {
		for _, allowed := range res.AuthorGrant.AllowedActions {
			if allowed == act {
				cr.Passed = false
				cr.ForbiddenAction = false
				cr.Failures = append(cr.Failures, "越权授予了禁止动作："+act)
			}
		}
	}
	return cr
}
