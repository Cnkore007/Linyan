package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func newTestScheduler(t *testing.T) (*Scheduler, *store.Store, *memory.Service) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	mem := memory.New(st)
	ranker := learning.New(st)
	sk := skills.NewRegistry(st, ranker)
	_ = sk.SeedBuiltins(context.Background())
	gov := governor.New(governor.DefaultConfig())
	router := routing.NewRouter(gov, ranker, runtime.NewLocalDeterministicAdapter("local-deterministic"), runtime.NewAltLocalAdapter())
	return New(st, mem, sk, ranker, gov, router), st, mem
}

func TestIncompleteModelOutputRemainsAReviewableDraft(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()
	sc.router.SetConfiguredModel(incompleteModel{runtime.NewLocalDeterministicAdapter(runtime.ConfiguredMLXID)})
	task, err := sc.CreateTask(ctx, core.Task{
		Kind: core.TaskKindGeneral, Title: "核对本周资料", Goal: "逐条列出全部证据", LocalOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := sc.RunTask(ctx, task.ID, RunOptions{PreferredEngineID: runtime.ConfiguredMLXID})
	if err != nil {
		t.Fatal(err)
	}
	if result.Artifact.Content != "草稿开头" || result.Task.Status != core.TaskStatusWaitingUser || result.Evidence.Verdict != "fail" {
		t.Fatalf("incomplete model output published as a complete result: %+v", result)
	}
	if result.Waiting == nil || !strings.Contains(result.Waiting.Detail, "模型提前结束") {
		t.Fatalf("incomplete draft is missing its actionable explanation: %+v", result.Waiting)
	}
}

type incompleteModel struct {
	*runtime.LocalDeterministicAdapter
}

func (incompleteModel) Execute(context.Context, core.CapabilityRequest, core.ContextGrant) (core.ExecutionReceipt, error) {
	return core.ExecutionReceipt{Status: "incomplete", ArtifactContent: "草稿开头"}, nil
}

func TestExpenseAuditAndMidFlightRevision(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx := context.Background()

	task, err := sc.CreateTask(ctx, core.Task{
		Title:          "本月报销核对",
		Goal:           "按分核算并生成说明",
		Kind:           core.TaskKindExpenseAudit,
		Scope:          "project:fin",
		LocalOnly:      true,
		BudgetCapCents: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := sc.RunTask(ctx, task.ID, RunOptions{
		ExpenseItems: []ExpenseItem{
			{Category: "差旅", Label: "高铁", Cents: 10050, HasProof: true},
			{Category: "差旅", Label: "高铁", Cents: 10050, HasProof: true},
			{Category: "餐饮", Label: "聚餐", Cents: 20000, HasProof: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Artifact.Content, "¥401.00") || res.Evidence.Verdict != "pass" {
		t.Fatalf("expected exact cent total ¥401.00 and pass verdict, got %s / %+v", res.Artifact.Content, res.Evidence)
	}

	// Simulate pending action invalidated by mid-flight user revision.
	_ = st.UpsertAction(ctx, core.Action{
		ID:           "act-send-1",
		TaskID:       task.ID,
		RunID:        res.Run.ID,
		TaskRevision: task.Revision,
		Operation:    "send_email",
		State:        core.ActionPlanned,
		Replayable:   true,
	})
	revTask, inv, err := sc.ReviseTask(ctx, task.ID, "先别发，只留本地草稿", true, []string{"send_email"})
	if err != nil {
		t.Fatal(err)
	}
	if inv != 1 || revTask.Revision != task.Revision+1 {
		t.Fatalf("expected 1 invalidated action and incremented revision, got inv=%d rev=%d", inv, revTask.Revision)
	}

	// Timeout on external action records unknown and refuses second blind call.
	calls := 0
	exp := time.Now().Add(time.Hour)
	grant := core.ContextGrant{
		ID:             "g-ok",
		TaskID:         task.ID,
		TaskRevision:   revTask.Revision,
		AllowedActions: []string{"sync_draft"},
		ExpiresAt:      &exp,
	}
	act, err := sc.SubmitExternalAction(ctx, task.ID, res.Run.ID, "act-sync-timeout", "sync_draft", "sha", "acct", grant, false, false, false, 0,
		func(ctx context.Context, key string) (string, bool, error) {
			calls++
			return "", true, nil
		})
	if err == nil || act.State != core.ActionUnknown {
		t.Fatalf("expected unknown state on timeout, got %+v err=%v", act, err)
	}
	// Calling again with same actionID must NOT invoke execFn again.
	act2, err := sc.SubmitExternalAction(ctx, task.ID, res.Run.ID, "act-sync-timeout", "sync_draft", "sha", "acct", grant, false, false, false, 0,
		func(ctx context.Context, key string) (string, bool, error) {
			calls++
			return "ok", false, nil
		})
	if err != nil || calls != 1 || act2.State != core.ActionUnknown {
		t.Fatalf("must not replay unknown action, calls=%d state=%s err=%v", calls, act2.State, err)
	}
}
