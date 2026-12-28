package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

const (
	roleReader   = "reader"
	roleWriter   = "writer"
	roleVerifier = "verifier"
	rolePlanner  = "planner"
)

var (
	errInvalidExecutionGraph = errors.New("云端计划未通过本机编排验证，可以继续使用本机计划")
	errGraphInputsChanged    = errors.New("任务资料、技能或草稿基准已变化，请重新预览或修订任务")
	graphID                  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

type executionStep struct {
	ID            string   `json:"id"`
	Role          string   `json:"role"`
	DependsOn     []string `json:"depends_on"`
	SourceIndexes []int    `json:"source_indexes,omitempty"`
	Reads         []string `json:"reads"`
	Writes        []string `json:"writes"`
	Capabilities  []string `json:"capabilities"`
	Accept        string   `json:"accept"`
	OnFailure     string   `json:"on_failure"`
}

type executionGraph struct {
	SkillID       string          `json:"skill_id"`
	MissingInputs []string        `json:"missing_inputs"`
	Steps         []executionStep `json:"steps"`
}

var graphRoleLimits = map[string]executionStep{
	roleReader:   {Role: roleReader, Reads: []string{"selected_sources"}, Writes: []string{"frozen_evidence"}, Capabilities: []string{"read_local"}, Accept: "scope_checked", OnFailure: "ask_user"},
	roleWriter:   {Role: roleWriter, Reads: []string{"task_requirements", "frozen_evidence"}, Writes: []string{"draft"}, Capabilities: []string{"draft_local"}, Accept: "draft_well_formed", OnFailure: "local_fallback"},
	roleVerifier: {Role: roleVerifier, Reads: []string{"task_requirements", "frozen_evidence", "draft"}, Writes: []string{"verification"}, Capabilities: []string{"verify_local"}, Accept: "claims_checked", OnFailure: "ask_user"},
}

var missingInputLabels = map[string]string{
	"scope": "请确认任务范围。", "requirements": "请补充任务的具体要求。",
	"time_range": "请确认报告的时间范围。", "evidence": "请选择或补充可核对的来源。",
	"acceptance": "请补充交付物的验收条件。",
}

func defaultExecutionGraph(skillID string) executionGraph {
	reader, writer, verifier := graphRoleLimits[roleReader], graphRoleLimits[roleWriter], graphRoleLimits[roleVerifier]
	reader.ID, writer.ID, verifier.ID = "read", "draft", "verify"
	reader.DependsOn = []string{}
	writer.DependsOn = []string{reader.ID}
	verifier.DependsOn = []string{reader.ID, writer.ID}
	return executionGraph{SkillID: skillID, MissingInputs: []string{}, Steps: []executionStep{reader, writer, verifier}}
}

func (g executionGraph) step(role string) executionStep {
	for _, step := range g.Steps {
		if step.Role == role {
			return step
		}
	}
	return executionStep{}
}

func parseExecutionGraph(content string, allowedSkillIDs []string, sourceCount int) (executionGraph, error) {
	var graph executionGraph
	if len(content) > 12_000 {
		return graph, errInvalidExecutionGraph
	}
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&graph); err != nil || decoder.Decode(new(any)) != io.EOF {
		return graph, errInvalidExecutionGraph
	}
	if graph.SkillID == "none" {
		graph.SkillID = ""
	}
	if graph.SkillID != "" && !slices.Contains(allowedSkillIDs, graph.SkillID) {
		return graph, errInvalidExecutionGraph
	}
	if len(graph.MissingInputs) != 0 {
		if len(graph.Steps) != 0 || graph.SkillID != "" || len(graph.MissingInputs) > len(missingInputLabels) {
			return graph, errInvalidExecutionGraph
		}
		seen := make(map[string]bool)
		for _, input := range graph.MissingInputs {
			if missingInputLabels[input] == "" || seen[input] {
				return graph, errInvalidExecutionGraph
			}
			seen[input] = true
		}
		return graph, nil
	}
	if len(graph.Steps) < 3 || len(graph.Steps) > max(1, sourceCount)+2 {
		return graph, errInvalidExecutionGraph
	}
	knownIDs := make(map[string]bool)
	var readers []executionStep
	var writer, verifier executionStep
	for _, step := range graph.Steps {
		limit, knownRole := graphRoleLimits[step.Role]
		if !graphID.MatchString(step.ID) || step.ID == "planning" || step.ID == "cloud-review" || knownIDs[step.ID] || !knownRole ||
			!sameGraphSet(step.Reads, limit.Reads) || !sameGraphSet(step.Writes, limit.Writes) || !sameGraphSet(step.Capabilities, limit.Capabilities) ||
			step.Accept != limit.Accept || step.OnFailure != limit.OnFailure || step.Role != roleReader && len(step.SourceIndexes) != 0 {
			return graph, errInvalidExecutionGraph
		}
		knownIDs[step.ID] = true
		switch step.Role {
		case roleReader:
			if len(step.DependsOn) != 0 {
				return graph, errInvalidExecutionGraph
			}
			slices.Sort(step.SourceIndexes)
			readers = append(readers, step)
		case roleWriter:
			if writer.ID != "" {
				return graph, errInvalidExecutionGraph
			}
			writer = step
		case roleVerifier:
			if verifier.ID != "" {
				return graph, errInvalidExecutionGraph
			}
			verifier = step
		}
	}
	if writer.ID == "" || verifier.ID == "" || len(readers) == 0 || !validGraphReaderGroups(readers, sourceCount) {
		return graph, errInvalidExecutionGraph
	}
	// Canonical order keeps independent reader scheduling and evidence merging deterministic.
	slices.SortFunc(readers, func(a, b executionStep) int { return strings.Compare(a.ID, b.ID) })
	readerIDs := make([]string, 0, len(readers))
	for _, reader := range readers {
		readerIDs = append(readerIDs, reader.ID)
	}
	if !sameGraphSet(writer.DependsOn, readerIDs) || !sameGraphSet(verifier.DependsOn, append(slices.Clone(readerIDs), writer.ID)) {
		return graph, errInvalidExecutionGraph
	}
	writer.DependsOn, verifier.DependsOn = readerIDs, append(slices.Clone(readerIDs), writer.ID)
	graph.Steps = append(readers, writer, verifier)
	return graph, nil
}

func validGraphReaderGroups(readers []executionStep, sourceCount int) bool {
	if len(readers) == 1 && len(readers[0].SourceIndexes) == 0 {
		return true
	}
	if sourceCount == 0 {
		return false
	}
	seen := make(map[int]bool, sourceCount)
	for _, reader := range readers {
		if len(reader.SourceIndexes) == 0 {
			return false
		}
		for _, index := range reader.SourceIndexes {
			if index < 1 || index > sourceCount || seen[index] {
				return false
			}
			seen[index] = true
		}
	}
	return len(seen) == sourceCount
}

func (g executionGraph) readers() []executionStep {
	var readers []executionStep
	for _, step := range g.Steps {
		if step.Role == roleReader {
			readers = append(readers, step)
		}
	}
	return readers
}

func sameGraphSet(actual, expected []string) bool {
	if len(actual) != len(expected) {
		return false
	}
	for _, value := range expected {
		if !slices.Contains(actual, value) {
			return false
		}
	}
	return true
}

type graphSnapshot struct {
	Scope              string   `json:"scope"`
	ProjectID          string   `json:"project_id,omitempty"`
	CustomerID         string   `json:"customer_id,omitempty"`
	TaskKind           string   `json:"task_kind"`
	RequirementsDigest string   `json:"requirements_digest"`
	AcceptanceDigest   string   `json:"acceptance_digest"`
	EvidenceDigest     string   `json:"evidence_digest,omitempty"`
	PolicyDigest       string   `json:"policy_digest"`
	PreferenceDigest   string   `json:"preference_digest,omitempty"`
	SkillVersion       string   `json:"skill_version,omitempty"`
	SkillDigest        string   `json:"skill_digest,omitempty"`
	TimeStart          string   `json:"time_start,omitempty"`
	TimeEnd            string   `json:"time_end,omitempty"`
	TimeZone           string   `json:"time_zone,omitempty"`
	TimeEndExclusive   bool     `json:"time_end_exclusive,omitempty"`
	AllowedActions     []string `json:"allowed_actions"`
}

func executionSnapshot(task core.Task, evidenceDigest, policyDigest string) graphSnapshot {
	snapshot := graphSnapshot{
		Scope: task.Scope, ProjectID: weekly.ProjectID(task), CustomerID: weekly.CustomerID(task), TaskKind: string(task.Kind),
		RequirementsDigest: graphDigest([]string{task.Title, task.Goal}), AcceptanceDigest: graphDigest(task.AcceptanceCriteria),
		EvidenceDigest: evidenceDigest, PolicyDigest: policyDigest,
		AllowedActions: []string{"read_local", "draft_local", "verify_local"},
	}
	if task.Kind == core.TaskKindWeeklyReport {
		window := weekly.EvidenceWindow(task, task.CreatedAt)
		snapshot.TimeStart, snapshot.TimeEnd = window.Start.Format(time.RFC3339Nano), window.End.Format(time.RFC3339Nano)
		snapshot.TimeZone, snapshot.TimeEndExclusive = window.TimeZone, window.Exclusive
	}
	return snapshot
}

func executionPermitted(snapshot graphSnapshot, forbidden []string) bool {
	return !slices.ContainsFunc(snapshot.AllowedActions, func(action string) bool {
		return slices.Contains(forbidden, action)
	})
}

func graphDigest(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return digestString(string(data))
}

func graphRecord(task core.Task, graph executionGraph, snapshot graphSnapshot, origin string) store.ExecutionGraphRecord {
	graphData, _ := json.Marshal(graph)
	snapshotData, _ := json.Marshal(snapshot)
	return store.ExecutionGraphRecord{
		TaskID: task.ID, Revision: task.Revision, Graph: graphData, Snapshot: snapshotData, Origin: origin,
		Digest: graphDigest([]json.RawMessage{graphData, snapshotData}),
	}
}

func readExecutionGraph(ctx context.Context, st *store.Store, task core.Task) (*store.ExecutionGraphRecord, executionGraph, graphSnapshot, error) {
	var graph executionGraph
	var snapshot graphSnapshot
	record, err := st.GetExecutionGraph(ctx, task.ID, task.Revision)
	if err != nil || record == nil {
		return record, graph, snapshot, err
	}
	if err := json.Unmarshal(record.Graph, &graph); err != nil {
		return nil, graph, snapshot, err
	}
	err = json.Unmarshal(record.Snapshot, &snapshot)
	return record, graph, snapshot, err
}

func artifactBase(ctx context.Context, st *store.Store, taskID string) (string, error) {
	artifacts, err := st.ListArtifactsByTask(ctx, taskID)
	if err != nil {
		return "", err
	}
	var current core.Artifact
	for _, artifact := range artifacts {
		if artifact.Version > current.Version {
			current = artifact
		}
	}
	return fmt.Sprintf("%s@%d#%s", current.ID, current.Version, digestString(current.Content)), nil
}

type ExecutionGraphStatus struct {
	TaskRevision  int                   `json:"task_revision"`
	Status        string                `json:"status"`
	MissingInputs []string              `json:"missing_inputs,omitempty"`
	Steps         []ExecutionStepStatus `json:"steps"`
}

type ExecutionStepStatus struct {
	ID            string   `json:"id"`
	Role          string   `json:"role"`
	Status        string   `json:"status"`
	DependsOn     []string `json:"depends_on,omitempty"`
	SourceIndexes []int    `json:"source_indexes,omitempty"`
	SkillID       string   `json:"skill_id,omitempty"`
	SkillVersion  string   `json:"skill_version,omitempty"`
	Model         string   `json:"model,omitempty"`
	Condition     string   `json:"condition,omitempty"`
}

func (s *Scheduler) ExecutionGraphStatus(ctx context.Context, taskID string) (ExecutionGraphStatus, error) {
	result := ExecutionGraphStatus{Status: "unplanned", Steps: []ExecutionStepStatus{}}
	err := s.store.Transaction(ctx, func(tx *store.Store) error {
		task, err := getControlledTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		result.TaskRevision = task.Revision
		if task.Status == core.TaskStatusPaused || task.Status == core.TaskStatusCancelled {
			result.Status = string(task.Status)
		}
		record, graph, _, err := readExecutionGraph(ctx, tx, *task)
		if err != nil || record == nil {
			return err
		}
		result.Status = "ready"
		if task.Status == core.TaskStatusPaused || task.Status == core.TaskStatusCancelled {
			result.Status = string(task.Status)
		}
		if len(graph.MissingInputs) != 0 {
			if result.Status == "ready" {
				result.Status = "missing_inputs"
			}
			for _, key := range graph.MissingInputs {
				result.MissingInputs = append(result.MissingInputs, missingInputLabels[key])
			}
		}
		checkpoints, err := tx.ExecutionCheckpoints(ctx, *record, "")
		if err != nil {
			return err
		}
		latest := make(map[string]store.StepCheckpoint, len(checkpoints))
		for _, checkpoint := range checkpoints {
			latest[checkpoint.StepID] = checkpoint
		}
		steps := append([]executionStep(nil), graph.Steps...)
		if _, ok := latest["planning"]; ok {
			steps = append([]executionStep{{ID: "planning", Role: rolePlanner}}, steps...)
		}
		if _, ok := latest["cloud-review"]; ok {
			steps = append(steps, executionStep{ID: "cloud-review", Role: roleVerifier, DependsOn: []string{graph.step(roleVerifier).ID}})
		}
		for _, step := range steps {
			status := ExecutionStepStatus{ID: step.ID, Role: step.Role, Status: "pending", DependsOn: step.DependsOn, SourceIndexes: step.SourceIndexes, Condition: step.Accept}
			if checkpoint, ok := latest[step.ID]; ok {
				status.Status, status.Condition = checkpoint.Status, checkpoint.Condition
				status.SkillID, status.SkillVersion, status.Model = checkpoint.SkillID, checkpoint.SkillVersion, checkpoint.Model
			}
			if checkExternalOutput(ctx, tx, *task, status.ID+"\n"+status.SkillID+"\n"+status.SkillVersion+"\n"+status.Model+"\n"+strings.Join(status.DependsOn, "\n")) != nil {
				status.ID, status.DependsOn = step.Role, nil
				status.SkillID, status.SkillVersion, status.Model = "", "", ""
			}
			result.Steps = append(result.Steps, status)
		}
		return nil
	})
	return result, err
}

func nextArtifactVersion(artifacts []core.Artifact) int {
	var version int
	for _, artifact := range artifacts {
		version = max(version, artifact.Version)
	}
	return version + 1
}
