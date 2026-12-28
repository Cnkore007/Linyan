package scheduler

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

func graphEvidenceForLocal(snapshots []localsource.Snapshot, opts RunOptions) string {
	if len(snapshots) == 0 && len(opts.RawCommits) == 0 && len(opts.ReleaseReceipts) == 0 && len(opts.ExpenseItems) == 0 && opts.TimeRangeLabel == "" {
		return ""
	}
	return graphDigest(struct {
		Sources   []localsource.Snapshot
		Commits   []string
		Receipts  []string
		Expenses  []ExpenseItem
		TimeRange string
	}{snapshots, opts.RawCommits, opts.ReleaseReceipts, opts.ExpenseItems, opts.TimeRangeLabel})
}

func localWriterInput(graph preparedExecutionGraph, request core.CapabilityRequest, plan core.ExecutionPlan, model, identity string) string {
	return graphDigest(struct {
		Snapshot string
		Engine   string
		Model    string
		Identity string
		Inputs   map[string]any
	}{graph.record.Digest, plan.EngineID, model, identity, request.Inputs})
}

func localWriterModel(adapter runtime.ExecutorAdapter, plan core.ExecutionPlan) string {
	if model, ok := adapter.(interface{ ConfiguredModelIdentity() string }); ok {
		if identity := model.ConfiguredModelIdentity(); identity != "" {
			return identity
		}
	}
	return plan.EngineID
}

func startLocalGraph(ctx context.Context, st *store.Store, task core.Task, graph preparedExecutionGraph, attemptID string, epoch int64, writer store.StepCheckpoint, resumed bool) error {
	return st.Transaction(ctx, func(tx *store.Store) error {
		current, err := getControlledTask(ctx, tx, task.ID)
		if err != nil {
			return err
		}
		actualEpoch, err := tx.TaskDispatchEpoch(ctx, task.ID)
		if err != nil {
			return err
		}
		if current.Revision != task.Revision || current.Status == core.TaskStatusCancelled || actualEpoch != epoch {
			return errGraphInputsChanged
		}
		if err := validateLocalGraphInputs(ctx, tx, task, graph, writer.ArtifactBase); err != nil {
			return err
		}
		if resumed {
			checkpoints, err := tx.ExecutionCheckpoints(ctx, graph.record, attemptID)
			if err != nil {
				return err
			}
			for _, checkpoint := range checkpoints {
				if checkpoint.StepID == writer.StepID && checkpoint.Status == "running" && checkpoint.InputDigest == writer.InputDigest && checkpoint.ArtifactBase == writer.ArtifactBase {
					return nil
				}
			}
			return errGraphInputsChanged
		}
		if err := tx.SaveExecutionGraph(ctx, graph.record); err != nil {
			return err
		}
		if err := freezeReaders(ctx, tx, task, graph, attemptID, nil); err != nil {
			return err
		}
		if err := recordWriterSelection(ctx, tx, task, graph, attemptID, writer, nil); err != nil {
			return err
		}
		return tx.SaveStepCheckpoint(ctx, graph.record, attemptID, writer)
	})
}

func validateLocalGraphInputs(ctx context.Context, st *store.Store, task core.Task, graph preparedExecutionGraph, expectedBase string) error {
	base, err := artifactBase(ctx, st, task.ID)
	if err != nil {
		return err
	}
	policies, err := st.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return err
	}
	if base != expectedBase || graph.snapshot.PolicyDigest != graphDigest(policies) {
		return errGraphInputsChanged
	}
	if graph.snapshot.PreferenceDigest != "" {
		preferences, err := weeklyGraphPreferences(ctx, st, task, time.Now().UTC())
		if err != nil {
			return err
		}
		if graph.snapshot.PreferenceDigest != preferences.digest() {
			return errGraphInputsChanged
		}
	}
	fresh, err := prepareExecutionGraph(ctx, st, task, graph.snapshot, true)
	if err != nil {
		return err
	}
	if fresh.record.Digest != graph.record.Digest {
		return errGraphInputsChanged
	}
	return nil
}

type weeklyExecutionPreferences struct {
	rules     []core.MemoryNode
	template  *memory.PinnedRef
	riskFirst bool
}

func weeklyGraphPreferences(ctx context.Context, st *store.Store, task core.Task, now time.Time) (weeklyExecutionPreferences, error) {
	if task.Kind != core.TaskKindWeeklyReport {
		return weeklyExecutionPreferences{}, nil
	}
	service := memory.New(st)
	rules, err := service.ScopedRules(ctx, task.Scope, now)
	if err != nil {
		return weeklyExecutionPreferences{}, err
	}
	template, riskFirst, err := service.WeeklyTemplate(ctx, task)
	rules = slices.DeleteFunc(rules, func(rule core.MemoryNode) bool { return !weekly.MemoryMatchesCustomer(task, rule) })
	return weeklyExecutionPreferences{rules: rules, template: template, riskFirst: riskFirst}, err
}

func (prefs weeklyExecutionPreferences) digest() string {
	var template string
	if prefs.template != nil {
		template = prefs.template.Reference()
	}
	return graphDigest(struct {
		Rules     []core.MemoryNode
		Template  string
		RiskFirst bool
	}{prefs.rules, template, prefs.riskFirst})
}

func (prefs weeklyExecutionPreferences) sources(matched []core.MemoryNode) []string {
	var refs []string
	if prefs.template != nil {
		refs = append(refs, prefs.template.Reference())
	}
	for _, rule := range matched {
		refs = append(refs, fmt.Sprintf("memory:%s", rule.ID))
	}
	return refs
}
