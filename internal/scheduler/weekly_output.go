package scheduler

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

// WeeklyTaskView preserves the original words in the task and frozen review
// inputs. It returns a separate display copy under the active restrictions.
func WeeklyTaskView(ctx context.Context, db *store.Store, task core.Task) (core.Task, error) {
	if task.Kind != core.TaskKindWeeklyReport {
		return task, nil
	}
	terms, err := weekly.ForbiddenTerms(ctx, db, task, nil)
	if err != nil {
		return core.Task{}, err
	}
	return safeWeeklyTask(task, terms), nil
}

func safeWeeklyTask(task core.Task, terms []string) core.Task {
	task.Title = weeklySafeDraft(task.Title, terms)
	task.Goal = weeklySafeDraft(task.Goal, terms)
	task.AcceptanceCriteria = slices.Clone(task.AcceptanceCriteria)
	for i, criterion := range task.AcceptanceCriteria {
		task.AcceptanceCriteria[i] = weeklySafeDraft(criterion, terms)
	}
	task.Metadata = safeWeeklyMetadata(task.Metadata, terms)
	return task
}

func safeWeeklyMetadata(metadata map[string]any, terms []string) map[string]any {
	if len(metadata) == 0 || len(terms) == 0 {
		return metadata
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nil
	}
	var decoded map[string]any
	if json.Unmarshal(encoded, &decoded) != nil {
		return nil
	}
	return safeWeeklyValue(decoded, terms).(map[string]any)
}

func safeWeeklyValue(value any, terms []string) any {
	switch value := value.(type) {
	case string:
		return weeklySafeDraft(value, terms)
	case map[string]any:
		for key, item := range value {
			if weeklyRestrictedDraft(key, terms) {
				delete(value, key)
			} else {
				value[key] = safeWeeklyValue(item, terms)
			}
		}
	case []any:
		for i, item := range value {
			value[i] = safeWeeklyValue(item, terms)
		}
	}
	return value
}

func safeWeeklyWaiting(item core.WaitingItem, terms []string) core.WaitingItem {
	item.Title = weeklySafeDraft(item.Title, terms)
	item.Detail = weeklySafeDraft(item.Detail, terms)
	item.Resolution = weeklySafeDraft(item.Resolution, terms)
	return item
}

func WeeklyWaitingView(ctx context.Context, db *store.Store, item core.WaitingItem) (core.WaitingItem, error) {
	if item.TaskID == "" {
		return item, nil
	}
	task, err := db.GetTask(ctx, item.TaskID)
	if err != nil || task == nil || task.Kind != core.TaskKindWeeklyReport {
		return item, err
	}
	terms, err := weekly.ForbiddenTerms(ctx, db, *task, nil)
	if err != nil {
		return core.WaitingItem{}, err
	}
	return scopedWeeklyWaiting(ctx, db, *task, item, terms)
}

func scopedWeeklyWaiting(ctx context.Context, db *store.Store, task core.Task, item core.WaitingItem, terms []string) (core.WaitingItem, error) {
	visible, err := memory.WeeklyCorrectionVisible(ctx, db, task, item)
	if err != nil {
		return core.WaitingItem{}, err
	}
	if !visible {
		item.Detail = ""
		item.Resolution = ""
	}
	return safeWeeklyWaiting(item, terms), nil
}

// WeeklyRunView protects response-only data such as loaded skills and recalled
// nodes and withholds an artifact if it no longer meets the current policy.
func WeeklyRunView(ctx context.Context, db *store.Store, result *RunResult) error {
	if result.Task.Kind != core.TaskKindWeeklyReport {
		return nil
	}
	var inputs *store.WeeklyReviewInputs
	if result.Artifact.ID != "" {
		var err error
		inputs, err = db.GetWeeklyReviewInputs(ctx, result.Artifact.ID)
		if err != nil {
			return err
		}
		if result.Artifact.TaskID != result.Task.ID || result.Artifact.Scope != result.Task.Scope || !weekly.InputsMatchTask(result.Task, inputs) {
			return ErrWeeklyRestrictedDraft
		}
	}
	terms, err := weekly.ForbiddenTerms(ctx, db, result.Task, inputs)
	if err != nil {
		return err
	}
	if result.Artifact.ID != "" && !weekly.ArtifactTextAllowed(result.Artifact, terms) {
		return ErrWeeklyRestrictedDraft
	}
	if result.ExternalStepResult != nil && weeklyRestrictedDraft(result.ExternalStepResult.Content, terms) {
		return ErrWeeklyRestrictedDraft
	}
	scrubWeeklyEvidence(&result.Evidence, terms)
	task := result.Task
	result.Task = safeWeeklyTask(task, terms)
	result.Run.HandoffNote = weeklySafeDraft(result.Run.HandoffNote, terms)
	result.SkillSelect.Body = weeklySafeDraft(result.SkillSelect.Body, terms)
	result.SkillSelect.SelectedName = weeklySafeDraft(result.SkillSelect.SelectedName, terms)
	for i := range result.SkillSelect.Candidates {
		result.SkillSelect.Candidates[i].Name = weeklySafeDraft(result.SkillSelect.Candidates[i].Name, terms)
	}
	hiddenNodes := make(map[string]bool)
	for _, group := range []*[]core.MemoryNode{&result.Recalled.Rules, &result.Recalled.Semantic, &result.Recalled.Episodic, &result.Recalled.Procedural, &result.Recalled.AllNodes} {
		*group = slices.DeleteFunc(slices.Clone(*group), func(node core.MemoryNode) bool {
			if weekly.MemoryMatchesCustomer(task, node) {
				return false
			}
			hiddenNodes[node.ID] = true
			return true
		})
		for i := range *group {
			node := &(*group)[i]
			node.Title = weeklySafeDraft(node.Title, terms)
			node.Text = weeklySafeDraft(node.Text, terms)
			node.Source = weeklySafeDraft(node.Source, terms)
			node.Result = weeklySafeDraft(node.Result, terms)
			node.Metadata = safeWeeklyMetadata(node.Metadata, terms)
		}
	}
	result.Recalled.Edges = slices.DeleteFunc(slices.Clone(result.Recalled.Edges), func(edge core.MemoryEdge) bool {
		return hiddenNodes[edge.FromID] || hiddenNodes[edge.ToID]
	})
	for id := range hiddenNodes {
		delete(result.Recalled.Reasons, id)
	}
	if result.Waiting != nil {
		waiting := safeWeeklyWaiting(*result.Waiting, terms)
		result.Waiting = &waiting
	}
	return nil
}

func weeklyDetailView(ctx context.Context, db *store.Store, detail *TaskDetail) error {
	if detail.Task.Kind != core.TaskKindWeeklyReport {
		return nil
	}
	task := detail.Task
	terms, err := weekly.ForbiddenTerms(ctx, db, task, nil)
	if err != nil {
		return err
	}
	detail.Task = safeWeeklyTask(task, terms)
	visible := make(map[string][]string, len(detail.Artifacts))
	artifacts := detail.Artifacts[:0]
	for _, artifact := range detail.Artifacts {
		inputs, err := db.GetWeeklyReviewInputs(ctx, artifact.ID)
		if err != nil {
			return err
		}
		if artifact.Scope != task.Scope || !weekly.InputsMatchTask(task, inputs) {
			continue
		}
		artifactTerms := slices.Clone(terms)
		if inputs != nil {
			artifactTerms = append(artifactTerms, inputs.ForbiddenTerms...)
		}
		if !weekly.ArtifactTextAllowed(artifact, artifactTerms) {
			continue
		}
		visible[artifact.ID] = artifactTerms
		artifacts = append(artifacts, artifact)
	}
	detail.Artifacts = artifacts
	evidences := detail.Evidences[:0]
	for _, evidence := range detail.Evidences {
		if artifactTerms, ok := visible[evidence.ArtifactID]; ok {
			scrubWeeklyEvidence(&evidence, artifactTerms)
			evidences = append(evidences, evidence)
		}
	}
	detail.Evidences = evidences
	for i := range detail.Runs {
		detail.Runs[i].HandoffNote = weeklySafeDraft(detail.Runs[i].HandoffNote, terms)
	}
	for i := range detail.Actions {
		detail.Actions[i].ExternalReceipt = weeklySafeDraft(detail.Actions[i].ExternalReceipt, terms)
		detail.Actions[i].AccountRef = weeklySafeDraft(detail.Actions[i].AccountRef, terms)
	}
	for i, item := range detail.Waiting {
		detail.Waiting[i], err = scopedWeeklyWaiting(ctx, db, task, item, terms)
		if err != nil {
			return err
		}
	}
	detail.Adoptions = slices.DeleteFunc(detail.Adoptions, func(pin memory.PinnedRef) bool {
		_, ok := visible[pin.ArtifactID]
		return !ok
	})
	detail.UnverifiedArtifactIDs = slices.DeleteFunc(detail.UnverifiedArtifactIDs, func(id string) bool {
		_, ok := visible[id]
		return !ok
	})
	detail.WeeklyReuse, err = currentWeeklyReuse(ctx, db, task, detail, visible)
	return err
}

// CheckWeeklyDraftHistory prevents a prior version from becoming readable after
// the current revision or policy has tightened.
func CheckWeeklyDraftHistory(ctx context.Context, db *store.Store, taskID, artifactID string, history store.DraftHistory) error {
	task, err := db.GetTask(ctx, taskID)
	if err != nil || task == nil || task.Kind != core.TaskKindWeeklyReport {
		return err
	}
	inputs, err := db.GetWeeklyReviewInputs(ctx, artifactID)
	if err != nil {
		return err
	}
	if !weekly.InputsMatchTask(*task, inputs) {
		return store.ErrDraftNotFound
	}
	terms, err := weekly.ForbiddenTerms(ctx, db, *task, inputs)
	if err != nil {
		return err
	}
	for _, version := range history.Versions {
		if weeklyRestrictedDraft(version.Content, terms) {
			return ErrWeeklyRestrictedDraft
		}
	}
	return nil
}
