package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

var ErrWeeklyReplaySource = errors.New("周报缺少同项目、可核对且获准复盘的历史证据")

// WeeklyEvolutionSample carries structured evidence, provenance digests and a
// bounded rule fingerprint. It cannot hold report prose or source payloads.
type WeeklyEvolutionSample struct {
	Facts         []learning.WeeklyReplayFact
	Sources       []string
	Week          string
	Start         time.Time
	End           time.Time
	EndExclusive  bool
	Model         string
	RuleDigest    string
	SourceDigest  string
	RiskFirst     bool
	LayoutMutable bool
}

func WeeklyEvolutionCustomer(task core.Task) string {
	return learning.ExecutionDigest([]byte(weekly.CustomerID(task)))
}

// FreezeWeeklyEvolutionSample reads only the selected artifact and the data
// originally admitted into its blind review. The replay itself gets scalar facts.
func FreezeWeeklyEvolutionSample(ctx context.Context, db *store.Store, task core.Task, artifact core.Artifact) (WeeklyEvolutionSample, error) {
	project := weeklyProjectID(task)
	if project == "" || task.Scope != "project:"+project || artifact.Scope != task.Scope || artifact.TaskID != task.ID ||
		task.Kind != core.TaskKindWeeklyReport || artifact.ContentSHA256 != learning.ExecutionDigest([]byte(artifact.Content)) {
		return WeeklyEvolutionSample{}, ErrWeeklyReplaySource
	}
	input, err := db.GetWeeklyReviewInputs(ctx, artifact.ID)
	if err != nil {
		return WeeklyEvolutionSample{}, err
	}
	if input == nil || !weekly.InputsMatchTask(task, input) || input.TaskRevision != task.Revision || input.Goal == nil ||
		(weekly.CustomerID(task) != "" && input.Intent == nil) {
		return WeeklyEvolutionSample{}, ErrWeeklyReplaySource
	}
	runs, err := db.ListRunsByTask(ctx, task.ID)
	if err != nil {
		return WeeklyEvolutionSample{}, err
	}
	var model string
	for _, run := range runs {
		if run.ID == artifact.RunID && run.TaskRevision == task.Revision {
			model = run.EngineID
			break
		}
	}
	if model == "" || input.AsOf.IsZero() {
		return WeeklyEvolutionSample{}, ErrWeeklyReplaySource
	}
	terms, err := weeklyEditRestrictions(ctx, db, task, input)
	if err != nil {
		return WeeklyEvolutionSample{}, err
	}
	if !weekly.ArtifactTextAllowed(artifact, terms) {
		return WeeklyEvolutionSample{}, ErrWeeklyReplaySource
	}
	if input.Intent != nil && input.Intent.Start.IsZero() != input.Intent.End.IsZero() {
		return WeeklyEvolutionSample{}, ErrWeeklyReplaySource
	}
	window := weekly.ReviewWindow(task, input.AsOf, input.Intent)
	facts, sources, err := weeklyReplayProjection(task, window, input.RawCommits, input.ReleaseReceipts, input.LocalSourceInput)
	if err != nil {
		return WeeklyEvolutionSample{}, err
	}
	sources = append(sources, artifact.ID, task.ID)
	sources = append(sources, artifact.Sources...)
	if input.Intent != nil {
		sources = append(sources, input.Intent.PreferenceSources...)
	}
	for i, source := range sources {
		sources[i] = learning.EvolutionSourceDigest(source)
	}
	slices.Sort(sources)
	sources = slices.Compact(sources)
	available, err := learning.EvolutionSourcesAvailable(ctx, db, project, sources)
	if err != nil {
		return WeeklyEvolutionSample{}, err
	}
	if !available {
		return WeeklyEvolutionSample{}, ErrWeeklyReplaySource
	}
	lastIncluded := window.End
	if window.Exclusive {
		zone, err := time.LoadLocation(window.TimeZone)
		if err != nil {
			return WeeklyEvolutionSample{}, ErrWeeklyReplaySource
		}
		lastIncluded = lastIncluded.Add(-time.Nanosecond).In(zone)
	}
	year, week := lastIncluded.ISOWeek()
	frozenRules := append([]string{*input.Goal, input.TimeRangeLabel}, terms...)
	frozenRules = append(frozenRules, task.AcceptanceCriteria...)
	if input.Intent != nil {
		frozenRules = append(frozenRules, input.Intent.PreferenceSources...)
	}
	rules, err := json.Marshal(frozenRules)
	if err != nil {
		return WeeklyEvolutionSample{}, err
	}
	// Bind the exact historical source inputs inside the local snapshot. The
	// program only receives the scalar facts above.
	frozenInput, err := json.Marshal(input)
	if err != nil {
		return WeeklyEvolutionSample{}, err
	}
	sample := WeeklyEvolutionSample{
		Facts: facts, Sources: sources, Week: fmt.Sprintf("%04d-W%02d", year, week), Start: window.Start, End: window.End, EndExclusive: window.Exclusive, Model: model,
		RuleDigest: learning.ExecutionDigest(rules), SourceDigest: learning.ExecutionDigest(frozenInput),
	}
	if input.Intent != nil {
		sample.RiskFirst = input.Intent.RiskFirst
		sample.LayoutMutable = weeklyTrialMaySetOrder(*input.Intent)
	}
	return sample, nil
}

func weeklyReplayProjection(task core.Task, window weekly.Window, commits, receipts, local []string) ([]learning.WeeklyReplayFact, []string, error) {
	if window.Start.IsZero() || !window.Start.Before(window.End) || len(commits)+len(receipts)+len(local) > 500 {
		return nil, nil, ErrWeeklyReplaySource
	}
	project := weeklyProjectID(task)
	var sources []string
	addChange := func(raw string) bool {
		if len(raw) > 64*1024 {
			return false
		}
		change, ok := readWeeklyChange(raw)
		if !ok || change.ProjectID != project {
			return false
		}
		sources = append(sources, change.SourceID, change.SourceURL)
		for _, check := range change.Checks {
			sources = append(sources, check.SourceID, check.SourceURL)
		}
		return true
	}
	addReceipt := func(raw string) bool {
		if len(raw) > 64*1024 {
			return false
		}
		receipt, ok := readWeeklyReceipt(raw)
		if !ok || receipt.ProjectID != project {
			return false
		}
		sources = append(sources, receipt.SourceID, receipt.SourceURL, receipt.Revokes)
		return true
	}
	for _, raw := range commits {
		if !addChange(raw) {
			return nil, nil, ErrWeeklyReplaySource
		}
	}
	for _, raw := range receipts {
		if !addReceipt(raw) {
			return nil, nil, ErrWeeklyReplaySource
		}
	}
	for _, item := range local {
		ref, raw, ok := strings.Cut(item, "\n")
		if !ok || !(strings.HasSuffix(ref, weeklyChangeSuffix) && addChange(raw) || strings.HasSuffix(ref, weeklyReleaseSuffix) && addReceipt(raw)) {
			return nil, nil, ErrWeeklyReplaySource
		}
		sources = append(sources, ref)
	}
	rows := weeklyReportRowsInWindow(task, window, commits, receipts, local)
	if len(rows) == 0 {
		return nil, nil, ErrWeeklyReplaySource
	}
	facts := make([]learning.WeeklyReplayFact, 0, len(rows))
	for _, row := range rows {
		fact := learning.WeeklyReplayFact{Released: len(row.Receipts) > 0, Conflict: row.Conflict, Receipts: len(row.Receipts)}
		for _, change := range row.Changes {
			fact.Checks += len(change.Checks)
		}
		facts = append(facts, fact)
	}
	return facts, slices.DeleteFunc(sources, func(s string) bool { return s == "" }), nil
}

// ApplyWeeklyEvolutionTrial adds scoped diagnostics after the authoritative
// verifier has independently determined the release and authorization verdict.
func ApplyWeeklyEvolutionTrial(ctx context.Context, db *store.Store, in BlindReviewInput, evidence *core.Evidence) error {
	project := weeklyProjectID(in.Task)
	if project == "" || in.Task.Scope != "project:"+project || in.Task.Kind != core.TaskKindWeeklyReport ||
		evidence.Verdict == "fail" || !evidence.IndependentReview || evidence.ArtifactID != in.Artifact.ID {
		return nil
	}
	trial, err := learning.LoadWeeklyTrial(ctx, db, project, WeeklyEvolutionCustomer(in.Task), in.Task.CreatedAt)
	if err != nil || trial.ID == "" || trial.Review == learning.WeeklyBaseline {
		return err
	}
	facts, sources, err := weeklyReplayProjection(in.Task, weekly.ReviewWindow(in.Task, in.EvidenceAsOf, in.WeeklyIntent), in.RawCommits, in.ReleaseReceipts, in.LocalSourceInput)
	if errors.Is(err, ErrWeeklyReplaySource) {
		return nil
	}
	if err != nil {
		return err
	}
	sources = append(sources, trial.Sources...)
	sources = append(sources, in.Artifact.Sources...)
	sources = append(sources, in.Task.ID, in.Artifact.ID)
	available, err := learning.EvolutionSourcesAvailable(ctx, db, project, sources)
	if err != nil || !available {
		return err
	}
	rows, err := learning.ExecuteWeeklyProgram(trial.Review, facts)
	if err != nil {
		return err
	}
	messages := learning.WeeklyProgramMessages(rows)
	messages = slices.DeleteFunc(messages, func(message string) bool {
		return weeklyRestrictedDraft(message, in.ForbiddenTerms) || slices.Contains(evidence.Observations, message)
	})
	if len(messages) == 0 {
		return nil
	}
	inputs, err := json.Marshal(facts)
	if err != nil {
		return err
	}
	outputs, err := json.Marshal(messages)
	if err != nil {
		return err
	}
	event := learning.ExecutionEvent{
		ProjectID: project, TaskID: in.Task.ID, RevisionID: in.Task.Revision, RunID: in.Grant.RunID,
		StepID: "weekly-evolution", Role: "reviewer", ModelID: learning.WeeklyProgramVersion,
		SkillID: trial.ID, SkillVersion: learning.WeeklyProgramVersion, SkillDigest: learning.ExecutionDigest([]byte(trial.Review)),
		InputDigest: learning.ExecutionDigest(inputs), OutputDigest: learning.ExecutionDigest(outputs),
		Condition: "weekly_advisory_diagnostics", Kind: learning.ExecutionExecuted, SourceIDs: sources,
	}
	if err := learning.New(db).RecordExecution(ctx, event); err != nil {
		return err
	}
	evidence.Observations = append(evidence.Observations, messages...)
	return nil
}
