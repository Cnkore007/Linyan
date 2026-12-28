package learning

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	ExecutionCandidate = "candidate"
	ExecutionSelected  = "selected"
	ExecutionLoaded    = "loaded"
	ExecutionExecuted  = "executed"
	ExecutionVerified  = "verified"
	ExecutionEdited    = "edited"
	ExecutionAdopted   = "adopted"
	ExecutionFallback  = "fallback"
	ExecutionRevoked   = "revoked"
	ExecutionFailed    = "failed"
	ExecutionRevised   = "revised"

	FailureNetwork   = "network"
	FailureRateLimit = "rate_limit"
	FailureAuth      = "auth"
	FailureTimeout   = "timeout"
	FailureDenied    = "denied"
	FailureQuality   = "quality"
	FailureRuntime   = "runtime"
)

var eventLabel = regexp.MustCompile(`^[[:alnum:]_.:@+\-]{1,192}$`)

// ExecutionEvent records a phase for an exact task revision and skill version.
// Condition identifies a code path affected by the skill and carries no artifact text.
type ExecutionEvent struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"project_id"`
	TaskID       string    `json:"task_id"`
	RevisionID   int       `json:"revision_id"`
	RunID        string    `json:"run_id,omitempty"`
	StepID       string    `json:"step_id"`
	Role         string    `json:"role"`
	ModelID      string    `json:"model_id"`
	SkillID      string    `json:"skill_id,omitempty"`
	SkillVersion string    `json:"skill_version,omitempty"`
	SkillDigest  string    `json:"skill_digest,omitempty"`
	Kind         string    `json:"kind"`
	InputDigest  string    `json:"input_digest,omitempty"`
	OutputDigest string    `json:"output_digest,omitempty"`
	Condition    string    `json:"condition,omitempty"`
	Failure      string    `json:"failure,omitempty"`
	SourceIDs    []string  `json:"source_ids,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

func ExecutionDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func validDigest(digest string) bool {
	if len(digest) != 64 || strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// EvolutionSourceDigest keeps raw paths and provider identifiers out of the journal.
func EvolutionSourceDigest(sourceID string) string {
	const prefix = "source-sha256:"
	if value, ok := strings.CutPrefix(sourceID, prefix); ok && validDigest(value) {
		return sourceID
	}
	return prefix + ExecutionDigest([]byte(sourceID))
}

func (ev *ExecutionEvent) normalize() error {
	for _, label := range []string{ev.ProjectID, ev.TaskID, ev.StepID, ev.Role, ev.ModelID} {
		if !eventLabel.MatchString(label) {
			return errors.New("execution event requires project, task, step, role and model identifiers")
		}
	}
	for _, label := range []string{ev.RunID, ev.SkillID, ev.SkillVersion, ev.Condition} {
		if label != "" && !eventLabel.MatchString(label) {
			return errors.New("execution event contains an invalid label")
		}
	}
	for _, digest := range []string{ev.SkillDigest, ev.InputDigest, ev.OutputDigest} {
		if digest != "" && !validDigest(digest) {
			return errors.New("execution event contains an invalid digest")
		}
	}
	if ev.RevisionID < 1 {
		return errors.New("execution event requires a positive task revision")
	}
	needsSkillDigest := ev.Kind != ExecutionCandidate && ev.Kind != ExecutionSelected
	if ev.SkillID != "" && (ev.SkillVersion == "" || (needsSkillDigest && ev.SkillDigest == "")) ||
		ev.SkillID == "" && (ev.SkillVersion != "" || ev.SkillDigest != "") {
		return errors.New("execution event requires an exact skill version and digest")
	}
	switch ev.Kind {
	case ExecutionCandidate, ExecutionSelected, ExecutionLoaded:
		if ev.SkillID == "" {
			return errors.New("execution event phase requires a skill")
		}
	case ExecutionExecuted:
		if ev.InputDigest == "" || ev.OutputDigest == "" || ev.Condition == "" {
			return errors.New("executed phase requires concrete input, output and affected condition")
		}
	case ExecutionVerified, ExecutionEdited, ExecutionAdopted, ExecutionRevoked:
		if ev.OutputDigest == "" {
			return errors.New("feedback event requires a concrete output digest")
		}
	case ExecutionFailed:
		switch ev.Failure {
		case FailureNetwork, FailureRateLimit, FailureAuth, FailureTimeout, FailureDenied, FailureQuality, FailureRuntime:
		default:
			return errors.New("execution failure requires a known classification")
		}
	case ExecutionFallback, ExecutionRevised:
	default:
		return errors.New("unknown execution event phase")
	}
	if ev.Kind != ExecutionFailed && ev.Failure != "" {
		return errors.New("only a failure event can carry a failure classification")
	}
	sources := make([]string, 0, len(ev.SourceIDs))
	for _, id := range ev.SourceIDs {
		if id != "" {
			sources = append(sources, EvolutionSourceDigest(id))
		}
	}
	slices.Sort(sources)
	ev.SourceIDs = slices.Compact(sources)
	return nil
}

// RecordExecution deduplicates retries by semantic event identity. Source
// deletions take precedence over delayed events and imported history.
func (r *Ranker) RecordExecution(ctx context.Context, ev ExecutionEvent) error {
	if err := ev.normalize(); err != nil {
		return err
	}
	created := ev.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	ev.ID = ""
	ev.CreatedAt = time.Time{}
	identity, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	ev.ID = ExecutionDigest(identity)
	ev.CreatedAt = created
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	_, err = r.store.Queries().ExecContext(ctx, `INSERT INTO execution_history(id, project_id, task_id, event_json)
        SELECT ?, ?, ?, ? WHERE NOT EXISTS (
            SELECT 1 FROM evolution_source_deletions AS deleted, json_each(?, '$.source_ids') AS source
            WHERE deleted.project_id = ? AND deleted.source_digest = source.value
        ) ON CONFLICT(id) DO NOTHING`, ev.ID, ev.ProjectID, ev.TaskID, string(body), string(body), ev.ProjectID)
	return err
}

func (r *Ranker) ExecutionEvents(ctx context.Context, projectID, taskID string) ([]ExecutionEvent, error) {
	rows, err := r.store.Queries().QueryContext(ctx, `SELECT event_json FROM execution_history
        WHERE project_id = ? AND (task_id = ? OR ? = '')
        ORDER BY json_extract(event_json, '$.created_at'), id`, projectID, taskID, taskID)
	if err != nil {
		return nil, err
	}
	return readExecutionEvents(rows)
}

func readExecutionEvents(rows *sql.Rows) ([]ExecutionEvent, error) {
	defer rows.Close()
	events := []ExecutionEvent{}
	for rows.Next() {
		var raw string
		var event ExecutionEvent
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

// RecordExecutionFeedback keeps explicit task feedback independently of skill
// credit. Only exact outputs from actual executions earn a skill attribution.
func (r *Ranker) RecordExecutionFeedback(ctx context.Context, projectID, taskID string, revision int, kind, digest string, sourceIDs ...string) error {
	switch kind {
	case ExecutionEdited, ExecutionAdopted, ExecutionRevoked:
	default:
		return errors.New("invalid execution feedback phase")
	}
	events, err := r.ExecutionEvents(ctx, projectID, taskID)
	if err != nil {
		return err
	}
	task, err := r.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task == nil || task.Revision != revision || task.Scope != "project:"+projectID {
		return nil
	}
	artifacts, err := r.store.ListArtifactsByTask(ctx, taskID)
	if err != nil {
		return err
	}
	for _, artifact := range artifacts {
		if artifact.RunID == task.ActiveRunID && artifact.Scope == task.Scope && artifact.ContentSHA256 == digest {
			sourceIDs = append(sourceIDs, artifact.ID)
			sourceIDs = append(sourceIDs, artifact.Sources...)
		}
	}
	feedback := ExecutionEvent{ProjectID: projectID, TaskID: taskID, RevisionID: revision, RunID: task.ActiveRunID,
		StepID: "user-feedback", Role: "user", ModelID: "manual", Kind: kind, OutputDigest: digest, SourceIDs: append([]string{taskID}, sourceIDs...)}
	for _, ev := range events {
		if ev.RevisionID != revision || ev.OutputDigest != digest || ev.Kind != ExecutionExecuted || !authorExecutionRole(ev.Role) ||
			(ev.RunID != "" && ev.RunID != task.ActiveRunID) {
			continue
		}
		feedback.SourceIDs = append(feedback.SourceIDs, ev.SourceIDs...)
		if ev.SkillID == "" {
			continue
		}
		ev.Kind = kind
		ev.CreatedAt = time.Time{}
		ev.SourceIDs = append(ev.SourceIDs, sourceIDs...)
		if err := r.RecordExecution(ctx, ev); err != nil {
			return err
		}
	}
	return r.RecordExecution(ctx, feedback)
}

func authorExecutionRole(role string) bool {
	return role == "author" || role == "writer"
}

func (r *Ranker) ForgetExecutionSource(ctx context.Context, projectID, sourceID string) error {
	if !eventLabel.MatchString(projectID) || sourceID == "" {
		return errors.New("source deletion requires a project and source identifier")
	}
	_, err := r.store.Queries().ExecContext(ctx, `INSERT INTO evolution_source_deletions(project_id, source_digest)
        VALUES (?, ?) ON CONFLICT DO NOTHING`, projectID, EvolutionSourceDigest(sourceID))
	return err
}
