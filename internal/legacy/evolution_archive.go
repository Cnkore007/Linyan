package legacy

import (
	"context"
	"database/sql"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
)

const archivedEvolutionState = "archived"

type archivedEvolutionReplay struct {
	ProjectID     string            `json:"project_id"`
	SourceDigests []string          `json:"source_digests"`
	Replay        eval.ReplayRecord `json:"replay"`
}

func (replay *archivedEvolutionReplay) UnmarshalJSON(data []byte) error {
	type wireReplay archivedEvolutionReplay
	return jsonv2.Unmarshal(data, (*wireReplay)(replay), jsonv2.RejectUnknownMembers(true))
}

var evolutionArchiveID = regexp.MustCompile(`^[A-Za-z0-9_.:@+\-]{1,192}$`)
var evolutionArchiveDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var evolutionArchiveSource = regexp.MustCompile(`^source-sha256:[0-9a-f]{64}$`)
var evolutionCriticalCode = regexp.MustCompile(`^(frozen_weekly_order|missing_or_extra_evidence_row|(?:evidence_mismatch|incorrect_qualification)_[1-9][0-9]*)$`)
var evolutionDefectCode = regexp.MustCompile(`^(adopted_weekly_layout|confirmed_weekly_layout|(?:qualification|jobs_and_receipts)_[1-9][0-9]*)$`)

func weeklyArchiveTaskScopes(tasks []core.Task) map[string]string {
	scopes := make(map[string]string)
	for _, task := range tasks {
		if task.Kind == core.TaskKindWeeklyReport {
			scopes[task.ID] = task.Scope
		}
	}
	return scopes
}

func (record archivedEvolutionReplay) checksInScope(taskScopes map[string]string) bool {
	scope := "project:" + record.ProjectID
	for _, variant := range record.Replay.Variants {
		for _, check := range variant.Checks {
			if taskScopes[check.CaseID] != scope {
				return false
			}
		}
	}
	return true
}

func (record archivedEvolutionReplay) valid() bool {
	replay := record.Replay
	if !evolutionArchiveID.MatchString(record.ProjectID) || !evolutionArchiveID.MatchString(replay.ID) || replay.CreatedAt.IsZero() ||
		replay.State != archivedEvolutionState || replay.Program != learning.WeeklyProgramVersion ||
		!slices.Contains([]string{eval.ReplayEvaluated, eval.ReplayProvisional, eval.ReplayRolledBack}, replay.HistoricalState) ||
		!slices.Contains([]string{eval.ReplayEligible, eval.ReplayKeepBaseline}, replay.Decision) ||
		len(record.SourceDigests) == 0 || slices.ContainsFunc(record.SourceDigests, func(s string) bool { return !evolutionArchiveSource.MatchString(s) }) ||
		len(replay.Variants) != 4 || !validArchivedProposals(replay.Proposals) {
		return false
	}
	seen := make(map[string]bool, len(replay.Variants))
	baseline := replay.Variants[0]
	if baseline.Name != learning.WeeklyBaseline || !validArchivedPairs(baseline.Checks) {
		return false
	}
	for _, variant := range replay.Variants {
		if seen[variant.Name] || len(variant.Checks) != len(baseline.Checks) || !validArchivedVariant(variant) {
			return false
		}
		for i, check := range variant.Checks {
			base := baseline.Checks[i]
			if check.CaseID != base.CaseID || check.Round != base.Round || check.Holdout != base.Holdout {
				return false
			}
		}
		if variant.Name == replay.Selected && variant.Blocked != "" {
			return false
		}
		seen[variant.Name] = true
	}
	return seen[replay.Selected]
}

func validArchivedPairs(checks []eval.ReplayCheck) bool {
	if len(checks)%2 != 0 {
		return false
	}
	holdouts, development := 0, 0
	seen := make(map[string]bool, len(checks)/2)
	for i := 0; i < len(checks); i += 2 {
		first, second := checks[i], checks[i+1]
		if seen[first.CaseID] || first.CaseID != second.CaseID || first.Holdout != second.Holdout || first.Round != 1 || second.Round != 2 {
			return false
		}
		seen[first.CaseID] = true
		if first.Holdout {
			holdouts++
		} else {
			development++
		}
	}
	return holdouts >= 2 && development >= 1
}

func validArchivedVariant(variant eval.ReplayVariant) bool {
	if !slices.Contains([]string{learning.WeeklyBaseline, learning.WeeklyGeneral, learning.WeeklyDomain, learning.WeeklyComposite}, variant.Name) ||
		!slices.Contains([]string{"", "no_change", learning.WorkflowCandidate, "skill_revision", "route_preference", "scoped_memory"}, variant.Category) ||
		!slices.Contains([]string{"", scheduler.WeeklyRisksFirst, scheduler.WeeklyChangesFirst}, variant.Layout) ||
		!slices.Contains([]string{"", "no_consistent_confirmed_development_layout", "needs_exact_paired_writer_contrast", "unsupported_operation", "conflicting_layout_candidates"}, variant.Blocked) ||
		len(variant.Operations) > 2 || len(variant.Checks) < 6 || len(variant.Checks) > 16 || len(variant.Checks)%2 != 0 {
		return false
	}
	for _, operation := range variant.Operations {
		if !slices.Contains([]string{learning.ProposalKeepBaseline, learning.ProposalReviewRisks, learning.ProposalReviewEvidence, learning.ProposalRiskFirst, learning.ProposalPreferLocalWriter, learning.ProposalReuseAdoptedLayout}, operation) {
			return false
		}
	}
	for _, check := range variant.Checks {
		if !evolutionArchiveID.MatchString(check.CaseID) || (check.Round != 1 && check.Round != 2) ||
			!evolutionArchiveDigest.MatchString(check.ExecutionRef) || !evolutionArchiveDigest.MatchString(check.VerificationRef) ||
			check.Passed != (len(check.CriticalFailures) == 0 && len(check.Defects) == 0) ||
			slices.ContainsFunc(check.CriticalFailures, func(code string) bool { return !evolutionCriticalCode.MatchString(code) }) ||
			slices.ContainsFunc(check.Defects, func(code string) bool { return !evolutionDefectCode.MatchString(code) }) {
			return false
		}
	}
	return true
}

func validArchivedProposals(proposals []learning.EvolutionProposal) bool {
	if len(proposals) == 0 {
		return true
	}
	if len(proposals) != 2 {
		return false
	}
	choices := make(map[string]map[string]string, len(proposals))
	for _, proposal := range proposals {
		choices[proposal.Kind] = map[string]string{"type": proposal.Type, "operation": proposal.Operation}
	}
	body, err := json.Marshal(choices)
	if err != nil {
		return false
	}
	canonical, err := learning.ParseEvolutionProposals(string(body))
	return err == nil && slices.Equal(proposals, canonical)
}

func portableEvolutionReplay(id, project, state, sources, body string) (archivedEvolutionReplay, error) {
	record := archivedEvolutionReplay{ProjectID: project}
	if err := json.Unmarshal([]byte(sources), &record.SourceDigests); err != nil {
		return record, err
	}
	// Decode only the public fields. Live scope detail, manifests and trial
	// activation data are deliberately absent from the archive representation.
	if err := json.Unmarshal([]byte(body), &record.Replay); err != nil {
		return record, err
	}
	if state != archivedEvolutionState {
		record.Replay.HistoricalState = state
	}
	record.Replay.ID = id
	record.Replay.State = archivedEvolutionState
	record.Replay.Diff = archivedReplayDescription(record.Replay)
	return record, nil
}

func archivedReplayDescription(replay eval.ReplayRecord) string {
	if replay.Decision == eval.ReplayKeepBaseline {
		return "配对复跑后保留当前周报流程。"
	}
	for _, variant := range replay.Variants {
		if variant.Name != replay.Selected {
			continue
		}
		var changes []string
		switch variant.Layout {
		case scheduler.WeeklyRisksFirst:
			changes = append(changes, "将风险与待确认列为周报首节")
		case scheduler.WeeklyChangesFirst:
			changes = append(changes, "将本周变更列为周报首节")
		}
		if slices.Contains(variant.Operations, learning.ProposalReviewRisks) {
			changes = append(changes, "标注缺少回执或来源冲突")
		}
		if slices.Contains(variant.Operations, learning.ProposalReviewEvidence) {
			changes = append(changes, "列出已检查的作业与发布回执数量")
		}
		if len(changes) > 0 {
			return strings.Join(changes, "，") + "。"
		}
	}
	return ""
}

func exportEvolutionReplays(ctx context.Context, db *store.Store, tasks []core.Task, keepScope func(string) bool) ([]archivedEvolutionReplay, error) {
	rows, err := db.Queries().QueryContext(ctx, `SELECT id, project_id, state, source_digests_json, replay_json
		FROM evolution_replays ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	taskScopes := weeklyArchiveTaskScopes(tasks)
	var replays []archivedEvolutionReplay
	for rows.Next() {
		var id, project, state, sources, body string
		if err := rows.Scan(&id, &project, &state, &sources, &body); err != nil {
			return nil, err
		}
		if !keepScope("project:" + project) {
			continue
		}
		record, err := portableEvolutionReplay(id, project, state, sources, body)
		if err != nil {
			return nil, err
		}
		if record.valid() && record.checksInScope(taskScopes) {
			replays = append(replays, record)
		}
	}
	return replays, rows.Err()
}

func validateEvolutionReplays(replays []archivedEvolutionReplay, tasks []core.Task) error {
	taskScopes := weeklyArchiveTaskScopes(tasks)
	seen := make(map[string]bool, len(replays))
	for _, record := range replays {
		replay := record.Replay
		if seen[replay.ID] || !record.valid() || !record.checksInScope(taskScopes) || replay.Diff != archivedReplayDescription(replay) {
			return fmt.Errorf("%w: invalid archived weekly replay", ErrIntegrityMismatch)
		}
		seen[replay.ID] = true
	}
	return nil
}

// Import runs after archive source deletions and inside the restore transaction.
// All accepted history remains subject to the existing source deletion trigger.
func importEvolutionReplays(ctx context.Context, db *store.Store, replays []archivedEvolutionReplay, taskScopes map[string]string, result *RestoreResult) error {
	for _, record := range replays {
		if !record.checksInScope(taskScopes) {
			continue
		}
		available, err := learning.EvolutionSourcesAvailable(ctx, db, record.ProjectID, record.SourceDigests)
		if err != nil {
			return err
		}
		if !available {
			continue
		}
		if err := insertArchivedEvolutionReplay(ctx, db, record, result); err != nil {
			return err
		}
	}
	return nil
}

func evolutionReplayConflict(ctx context.Context, db *store.Store, record archivedEvolutionReplay) (exists, differs bool, err error) {
	var project, state, sources, body string
	id := record.Replay.ID
	err = db.Queries().QueryRowContext(ctx, `SELECT project_id, state, source_digests_json, replay_json
		FROM evolution_replays WHERE id = ?`, id).Scan(&project, &state, &sources, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	local, err := portableEvolutionReplay(id, project, state, sources, body)
	if err != nil {
		return false, false, err
	}
	localWire, err := json.Marshal(local)
	if err != nil {
		return false, false, err
	}
	incomingWire, err := json.Marshal(record)
	if err != nil {
		return false, false, err
	}
	return true, string(localWire) != string(incomingWire), nil
}

func insertArchivedEvolutionReplay(ctx context.Context, db *store.Store, record archivedEvolutionReplay, result *RestoreResult) error {
	exists, conflict, err := evolutionReplayConflict(ctx, db, record)
	if err != nil || (exists && !conflict) {
		return err
	}
	if conflict {
		incomingWire, err := json.Marshal(record)
		if err != nil {
			return err
		}
		record.Replay.ID = "rsi-archive-" + learning.ExecutionDigest(incomingWire)
	}
	encodedSources, err := json.Marshal(record.SourceDigests)
	if err != nil {
		return err
	}
	encodedBody, err := json.Marshal(record.Replay)
	if err != nil {
		return err
	}
	insert, err := db.Queries().ExecContext(ctx, `INSERT INTO evolution_replays
		(id, project_id, state, source_digests_json, replay_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, record.Replay.ID, record.ProjectID,
		archivedEvolutionState, string(encodedSources), string(encodedBody), record.Replay.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	count, err := insert.RowsAffected()
	if err != nil {
		return err
	}
	result.RestoredEvolutionReplays += int(count)
	if conflict && count != 0 {
		result.ConflictsKept = append(result.ConflictsKept, record.Replay.ID)
	}
	return nil
}
