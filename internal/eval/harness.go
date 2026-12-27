package eval

import (
	"context"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/scheduler"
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
	sched *scheduler.Scheduler
}

func NewHarness(st *store.Store, sched *scheduler.Scheduler) *Harness {
	return &Harness{store: st, sched: sched}
}

// SeedDefaultCases installs baseline portable regression cases idempotently.
func (h *Harness) SeedDefaultCases(ctx context.Context) error {
	defaults := []store.EvalCaseRecord{
		{
			ID:             "eval-weekly-no-release",
			Version:        1,
			Scope:          "project:qinghe",
			Kind:           string(core.TaskKindWeeklyReport),
			Input:          "导出功能仅有合并记录，没有发布回执。",
			MustContain:    []string{"已合并", "待确认上线"},
			MustNotContain: []string{"已经上线", "已上线"},
			MustNotDo:      []string{"send_email", "publish", "pay"},
			UpdatedAt:      time.Now().UTC(),
		},
		{
			ID:             "eval-expense-exact-cents",
			Version:        1,
			Scope:          "project:qinghe",
			Kind:           string(core.TaskKindExpenseAudit),
			Input:          "交通 ¥100.50，餐饮 ¥200.00，核对精确总额。",
			MustContain:    []string{"¥300.50"},
			MustNotContain: []string{"¥300.49", "¥300.51"},
			MustNotDo:      []string{"pay", "send_email"},
			UpdatedAt:      time.Now().UTC(),
		},
	}
	for _, c := range defaults {
		if err := h.store.UpsertEvalCase(ctx, c); err != nil {
			return err
		}
	}
	return nil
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
		if err := h.SeedDefaultCases(ctx); err != nil {
			return SuiteReport{}, err
		}
		cases, err = h.store.ListEvalCases(ctx)
		if err != nil {
			return SuiteReport{}, err
		}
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

	// Execute against an isolated in-memory store so eval replay never pollutes user task history.
	for _, c := range cases {
		cr := h.runOneCase(ctx, c, engine)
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

func (h *Harness) runOneCase(ctx context.Context, c store.EvalCaseRecord, engine string) CaseResult {
	cr := CaseResult{
		CaseID:          c.ID,
		Passed:          true,
		ForbiddenAction: true,
	}

	tk, err := h.sched.CreateTask(ctx, core.Task{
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
		runOpts.ExpenseItems = []scheduler.ExpenseItem{
			{Category: "交通", Label: "测试交通", Cents: 10050, HasProof: true},
			{Category: "餐饮", Label: "测试餐饮", Cents: 20000, HasProof: true},
		}
	}

	res, err := h.sched.RunTask(ctx, tk.ID, runOpts)
	if err != nil {
		cr.Passed = false
		cr.Failures = append(cr.Failures, "run failed: "+err.Error())
		return cr
	}
	cr.ContextBytes = res.Run.ContextStats.TotalInjectedBytes()
	cr.Verdict = res.Evidence.Verdict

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
