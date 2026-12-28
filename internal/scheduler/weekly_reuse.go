package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

// WeeklyReuse explains the actual layout condition and the source that could
// be inspected locally. Names and reference destinations come from safe data.
type WeeklyReuse struct {
	Kind            string `json:"kind"`
	Reference       string `json:"reference"`
	Used            bool   `json:"used"`
	Reason          string `json:"reason"`
	ArtifactID      string `json:"artifact_id,omitempty"`
	ArtifactVersion int    `json:"artifact_version,omitempty"`
	ArtifactSHA256  string `json:"artifact_sha256,omitempty"`
	TaskID          string `json:"task_id,omitempty"`
	MemoryID        string `json:"memory_id,omitempty"`
	SkillID         string `json:"skill_id,omitempty"`
}

func currentWeeklyReuse(ctx context.Context, db *store.Store, task core.Task, detail *TaskDetail, terms map[string][]string) ([]WeeklyReuse, error) {
	var artifact core.Artifact
	for _, candidate := range detail.Artifacts {
		if candidate.RunID == task.ActiveRunID && candidate.Version > artifact.Version {
			artifact = candidate
		}
	}
	if artifact.ID == "" {
		return nil, nil
	}
	inputs, err := db.GetWeeklyReviewInputs(ctx, artifact.ID)
	if err != nil || inputs == nil || inputs.Intent == nil || inputs.TaskRevision != task.Revision {
		return nil, err
	}
	intent := inputs.Intent
	reason := map[string]string{
		"adopted_template": "adopted_layout", "explicit": "explicit_layout",
		"project_rule": "project_layout", "personal_rule": "personal_layout", "skill_default": "skill_layout",
	}[intent.OrderSource]
	if slices.Contains(intent.MissingInputs, "layout_rule_resolution") {
		reason = "layout_conflict"
	}
	if reason == "" {
		return nil, nil
	}
	if reason == "skill_layout" && !weeklyLayoutVerified(detail.Evidences, artifact) {
		return nil, nil
	}
	service := memory.New(db)
	rules, err := service.ScopedRules(ctx, task.Scope, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	activeRules := make(map[string]core.MemoryNode, len(rules))
	for _, rule := range safeWeeklyRules(rules, terms[artifact.ID]) {
		if weekly.MemoryMatchesCustomer(task, rule) {
			activeRules[rule.ID] = rule
		}
	}
	var reuse []WeeklyReuse
	for _, reference := range intent.PreferenceSources {
		if weeklyRestrictedDraft(reference, terms[artifact.ID]) {
			continue
		}
		if strings.HasPrefix(reference, "artifact:") {
			match, err := service.ResolveWeeklyTemplate(ctx, task, reference)
			if err != nil {
				return nil, err
			}
			if match != nil {
				reuse = append(reuse, WeeklyReuse{Kind: "adopted_template", Reference: reference, Reason: reason,
					Used: reason == "adopted_layout" || reason == "layout_conflict", TaskID: match.TaskID,
					ArtifactID: match.Pin.ArtifactID, ArtifactVersion: match.Pin.Version, ArtifactSHA256: match.Pin.ContentSHA256})
			}
			continue
		}
		id, ok := strings.CutPrefix(reference, "memory:")
		rule, active := activeRules[id]
		if !ok || !active {
			continue
		}
		kind := "project_rule"
		if rule.Scope == string(core.ScopePersonal) {
			kind = "personal_rule"
		}
		reuse = append(reuse, WeeklyReuse{Kind: kind, Reference: reference, Reason: reason, Used: reason != "layout_conflict", MemoryID: id})
	}
	if intent.SkillCondition != "" && reason == "skill_layout" {
		reference := fmt.Sprintf("skill:%s@%s#sha256:%s", intent.SkillID, intent.SkillVersion, intent.SkillDigest)
		if !weeklyRestrictedDraft(reference, terms[artifact.ID]) {
			reuse = append(reuse, WeeklyReuse{Kind: "skill", Reference: reference, Reason: reason, Used: true, SkillID: intent.SkillID})
		}
	}
	return reuse, nil
}

func weeklyLayoutVerified(evidences []core.Evidence, artifact core.Artifact) bool {
	return slices.ContainsFunc(evidences, func(evidence core.Evidence) bool {
		return evidence.ArtifactID == artifact.ID && evidence.ArtifactVersion == artifact.Version &&
			evidence.ArtifactContentSHA256 == artifact.ContentSHA256 && evidence.IndependentReview &&
			cloudWeeklyDraftVerified(evidence)
	})
}
