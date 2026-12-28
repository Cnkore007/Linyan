package eval

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
)

const (
	ReplayEligible     = "eligible"
	ReplayKeepBaseline = "keep_baseline"
	ReplayEvaluated    = "evaluated"
	ReplayProvisional  = "provisional"
	ReplayRolledBack   = "rolled_back"
	ReplayWaitingKind  = "evolution_trial"
)

var (
	ErrReplayConsent    = errors.New("请单独确认用于本次本机复盘的周报")
	ErrReplaySample     = errors.New("请选同项目、同客户且互不重叠的周报；需一份有复盘依据的提案周报及两份留出周报")
	ErrReplayTransition = errors.New("复盘已失效、尚未通过门槛或当前有其他版本在试用")
)

type ReplayRequest struct {
	ProjectID          string         `json:"project_id"`
	DevelopmentTaskIDs []string       `json:"development_task_ids"`
	HoldoutTaskIDs     []string       `json:"holdout_task_ids"`
	Confirmed          bool           `json:"confirmed"`
	ExpectedRevisions  map[string]int `json:"expected_revisions"`
	ProposalToken      string         `json:"proposal_token,omitempty"`
}

type ReplayTask struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Revision int    `json:"revision"`
	Week     string `json:"week"`
	Trigger  string `json:"trigger"`
	Group    int    `json:"group"`
}

type ReplayCheck struct {
	CaseID           string   `json:"case_id"`
	Holdout          bool     `json:"holdout"`
	Round            int      `json:"round"`
	Passed           bool     `json:"passed"`
	CriticalFailures []string `json:"critical_failures"`
	Defects          []string `json:"defects"`
	ExecutionRef     string   `json:"execution_ref"`
	VerificationRef  string   `json:"verification_ref"`
}

type ReplayVariant struct {
	Name       string        `json:"name"`
	Category   string        `json:"category"`
	Operations []string      `json:"operations,omitempty"`
	Layout     string        `json:"layout,omitempty"`
	Blocked    string        `json:"blocked,omitempty"`
	Checks     []ReplayCheck `json:"checks"`
}

type ReplayRecord struct {
	ID              string                       `json:"id"`
	State           string                       `json:"state"`
	Decision        string                       `json:"decision"`
	Program         string                       `json:"program"`
	Variants        []ReplayVariant              `json:"variants"`
	Selected        string                       `json:"selected"`
	Diff            string                       `json:"diff"`
	CreatedAt       time.Time                    `json:"created_at"`
	HistoricalState string                       `json:"historical_state,omitempty"`
	Proposals       []learning.EvolutionProposal `json:"proposals,omitempty"`
}

type replayStorage struct {
	ReplayRecord
	Customer       string              `json:"customer"`
	EnabledAt      time.Time           `json:"enabled_at"`
	TrainingDigest string              `json:"training_digest"`
	Operations     []string            `json:"operations,omitempty"`
	Layout         string              `json:"layout,omitempty"`
	Manifest       []frozenReplayInput `json:"manifest"`
}

type frozenReplayInput struct {
	TaskID            string   `json:"task_id"`
	Revision          int      `json:"revision"`
	ModelDigest       string   `json:"model_digest"`
	RuleDigest        string   `json:"rule_digest"`
	InputDigest       string   `json:"input_digest"`
	SourceDigest      string   `json:"source_digest"`
	ArtifactID        string   `json:"artifact_id"`
	ArtifactVersion   int      `json:"artifact_version"`
	ArtifactDigest    string   `json:"artifact_digest"`
	Holdout           bool     `json:"holdout"`
	AdoptedLayout     string   `json:"adopted_layout,omitempty"`
	Trigger           *string  `json:"trigger,omitempty"`
	CorrectedLayout   string   `json:"corrected_layout,omitempty"`
	CorrectionSources []string `json:"correction_sources,omitempty"`
}

type replayInput struct {
	task               core.Task
	sample             scheduler.WeeklyEvolutionSample
	artifact           core.Artifact
	trigger            string
	adoptedLayout      string
	correctedLayout    string
	repeatedCorrection bool
	holdout            bool
	corrections        []replayCorrection
	correctionSources  []string
}

type EvolutionView struct {
	Tasks    []ReplayTask             `json:"tasks"`
	Replays  []ReplayRecord           `json:"replays"`
	Adoption learning.AdoptionMetrics `json:"adoption"`
}

func (h *Harness) Evolution(ctx context.Context, project string) (EvolutionView, error) {
	tasks, err := h.store.ListTasks(ctx)
	if err != nil {
		return EvolutionView{}, err
	}
	records, err := listReplays(ctx, h.store, project)
	if err != nil {
		return EvolutionView{}, err
	}
	journal, err := learning.New(h.store).ExecutionEvents(ctx, project, "")
	if err != nil {
		return EvolutionView{}, err
	}
	view := EvolutionView{Tasks: []ReplayTask{}, Replays: records, Adoption: learning.SummarizeAdoption(journal)}
	groups := make(map[string]int)
	var customers []string
	for _, task := range tasks {
		if !supportsReplay(task, project) {
			continue
		}
		picked, trigger, err := replayArtifact(ctx, h.store, task, journal)
		if err != nil {
			return EvolutionView{}, err
		}
		if picked == nil {
			continue
		}
		sample, err := scheduler.FreezeWeeklyEvolutionSample(ctx, h.store, task, *picked)
		if errors.Is(err, scheduler.ErrWeeklyReplaySource) {
			continue
		}
		if err != nil {
			return EvolutionView{}, err
		}
		customer := scheduler.WeeklyEvolutionCustomer(task)
		if trigger == "" {
			corrections, err := weeklyReplayCorrections(ctx, h.store, task, *picked)
			if err != nil {
				return EvolutionView{}, err
			}
			if len(corrections) != 0 {
				trigger = "correction"
			}
		}
		customers = append(customers, customer)
		view.Tasks = append(view.Tasks, ReplayTask{ID: task.ID, Title: "周报", Revision: task.Revision, Week: sample.Week, Trigger: trigger})
	}
	ordered := slices.Clone(customers)
	slices.Sort(ordered)
	for i, customer := range slices.Compact(ordered) {
		groups[customer] = i + 1
	}
	for i, customer := range customers {
		view.Tasks[i].Group = groups[customer]
	}
	return view, nil
}

func supportsReplay(task core.Task, project string) bool {
	return project != "" && task.Scope == "project:"+project &&
		(task.ProjectID == "" || task.ProjectID == project) && task.Kind == core.TaskKindWeeklyReport &&
		(task.Status == core.TaskStatusCompleted || task.Status == core.TaskStatusWaitingUser)
}

func replayArtifact(ctx context.Context, db *store.Store, task core.Task, journal []learning.ExecutionEvent) (*core.Artifact, string, error) {
	artifacts, err := db.ListArtifactsByTask(ctx, task.ID)
	if err != nil {
		return nil, "", err
	}
	evidence, err := db.ListEvidencesByTask(ctx, task.ID)
	if err != nil {
		return nil, "", err
	}
	var chosen *core.Artifact
	trigger := ""
	for i, art := range artifacts {
		if art.Scope != task.Scope || art.RunID != task.ActiveRunID || art.Kind != "markdown_draft" {
			continue
		}
		for _, ev := range evidence {
			if !ev.IndependentReview || ev.RunID != art.RunID || ev.ArtifactID != art.ID || ev.ArtifactVersion != art.Version ||
				ev.ArtifactContentSHA256 != art.ContentSHA256 || ev.CheckMethod != "independent_blind_verifier_v1" {
				continue
			}
			chosen = &artifacts[i]
			if actionableReplayFinding(ev) {
				trigger = "verification"
			}
			break
		}
		if chosen != nil {
			break
		}
	}
	if chosen != nil && trigger == "" {
		for _, ev := range journal {
			if ev.TaskID == task.ID && ev.RevisionID == task.Revision && ev.Kind == learning.ExecutionEdited &&
				(ev.RunID == "" || ev.RunID == chosen.RunID) {
				changed, err := substantiveReplayEdit(ctx, db, *chosen, ev.OutputDigest)
				if err != nil {
					return nil, "", err
				}
				if changed {
					trigger = "rework"
					break
				}
			}
		}
	}
	return chosen, trigger, nil
}

func substantiveReplayEdit(ctx context.Context, db *store.Store, artifact core.Artifact, priorDigest string) (bool, error) {
	rows, err := db.Queries().QueryContext(ctx, `SELECT content FROM artifact_edit_history WHERE artifact_id = ? ORDER BY version DESC`, artifact.ID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	current := strings.Join(strings.Fields(artifact.Content), " ")
	for rows.Next() {
		var prior string
		if err := rows.Scan(&prior); err != nil {
			return false, err
		}
		if learning.ExecutionDigest([]byte(prior)) == priorDigest {
			return strings.Join(strings.Fields(prior), " ") != current, nil
		}
	}
	return false, rows.Err()
}

func actionableReplayFinding(ev core.Evidence) bool {
	if ev.Verdict != "fail" && ev.Verdict != "warn" {
		return false
	}
	for _, finding := range ev.Findings {
		switch finding.Code {
		case "MISSING_CHANGE_SOURCE", "INVALID_CHANGE_SOURCE_LINK", "UNSUPPORTED_RELEASE_CLAIM", "INVALID_RELEASE_RECEIPT_LINK", "WEEKLY_CHECK_SOURCE_MISSING":
			return true
		}
	}
	return false
}

// ReplayWeekly first freezes explicitly approved historical cases, then runs
// each bounded workflow against copied scalar data outside the production store.
func (h *Harness) ReplayWeekly(ctx context.Context, req ReplayRequest) (ReplayRecord, error) {
	if !req.Confirmed {
		return ReplayRecord{}, ErrReplayConsent
	}
	frozen, err := h.readReplayInputs(ctx, req)
	if err != nil {
		return ReplayRecord{}, err
	}
	return h.savePairedReplay(ctx, req.ProjectID, frozen, nil)
}

func replayWindowsOverlap(a, b scheduler.WeeklyEvolutionSample) bool {
	if b.Start.Before(a.Start) {
		a, b = b, a
	}
	return b.Start.Before(a.End) || (!a.EndExclusive && b.Start.Equal(a.End))
}

type replayBatch struct {
	inputs   []replayInput
	customer string
	sources  []string
}

func (h *Harness) readReplayInputs(ctx context.Context, req ReplayRequest) (replayBatch, error) {
	count := len(req.DevelopmentTaskIDs) + len(req.HoldoutTaskIDs)
	if req.ProjectID == "" || len(req.ExpectedRevisions) != count || len(req.DevelopmentTaskIDs) == 0 || len(req.HoldoutTaskIDs) < 2 || count > 8 {
		return replayBatch{}, ErrReplaySample
	}
	var batch replayBatch
	sourceSet := make(map[string]bool)
	err := h.store.Transaction(ctx, func(db *store.Store) error {
		journal, err := learning.New(db).ExecutionEvents(ctx, req.ProjectID, "")
		if err != nil {
			return err
		}
		seen := make(map[string]bool, count)
		triggered := false
		for group, taskIDs := range [][]string{req.DevelopmentTaskIDs, req.HoldoutTaskIDs} {
			for _, id := range taskIDs {
				if id == "" || seen[id] {
					return ErrReplaySample
				}
				seen[id] = true
				task, err := db.GetTask(ctx, id)
				if err != nil {
					return err
				}
				if task == nil || task.Revision != req.ExpectedRevisions[id] || !supportsReplay(*task, req.ProjectID) {
					return ErrReplaySample
				}
				identity := scheduler.WeeklyEvolutionCustomer(*task)
				if batch.customer != "" && batch.customer != identity {
					return ErrReplaySample
				}
				batch.customer = identity
				artifact, trigger, err := replayArtifact(ctx, db, *task, journal)
				if err != nil {
					return err
				}
				if artifact == nil {
					return ErrReplaySample
				}
				if group == 0 && trigger != "" {
					triggered = true
				}
				frozen, err := scheduler.FreezeWeeklyEvolutionSample(ctx, db, *task, *artifact)
				if err != nil {
					return err
				}
				for _, previous := range batch.inputs {
					if replayWindowsOverlap(previous.sample, frozen) {
						return ErrReplaySample
					}
				}
				for _, source := range frozen.Sources {
					sourceSet[source] = true
				}
				var adoptedLayout string
				if adopted := exactReplayAdoption(journal, *task, *artifact); adopted != nil {
					adoptedLayout = scheduler.WeeklyReplayLayout(artifact.Content)
					for _, source := range adopted.SourceIDs {
						sourceSet[source] = true
					}
				}
				in := replayInput{task: *task, artifact: *artifact, sample: frozen, trigger: trigger, adoptedLayout: adoptedLayout, holdout: group == 1}
				in.corrections, err = weeklyReplayCorrections(ctx, db, *task, *artifact)
				if err != nil {
					return err
				}
				batch.inputs = append(batch.inputs, in)
			}
		}
		if repeated := bindReplayCorrections(batch.inputs, sourceSet); !triggered && !repeated {
			return ErrReplaySample
		}
		return nil
	})
	if err != nil {
		return replayBatch{}, err
	}
	for source := range sourceSet {
		batch.sources = append(batch.sources, source)
	}
	slices.Sort(batch.sources)
	return batch, nil
}

func (h *Harness) savePairedReplay(ctx context.Context, project string, batch replayBatch, proposals []learning.EvolutionProposal) (ReplayRecord, error) {
	record, err := runWeeklyPairs(ctx, batch.inputs, proposals)
	if err != nil {
		return ReplayRecord{}, err
	}
	record.ID = store.NewID("rsi")
	record.CreatedAt = time.Now().UTC()
	record.Customer = batch.customer
	if err := h.saveReplay(ctx, project, batch.sources, record); err != nil {
		return ReplayRecord{}, err
	}
	return record.ReplayRecord, nil
}
