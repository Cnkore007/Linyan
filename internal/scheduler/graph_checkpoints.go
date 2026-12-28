package scheduler

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

var attributionLabel = regexp.MustCompile(`^[[:alnum:]_.:@+\-]{1,192}$`)

func graphAttributionLabel(label string) string {
	if attributionLabel.MatchString(label) {
		return label
	}
	return "id-sha256:" + digestString(label)
}

func recordGraphEvent(ctx context.Context, st *store.Store, task core.Task, runID string, checkpoint store.StepCheckpoint, kind, failure string, sources []string) error {
	project := task.ProjectID
	if project == "" {
		project = strings.TrimPrefix(task.Scope, "project:")
	}
	return learning.New(st).RecordExecution(ctx, learning.ExecutionEvent{
		ProjectID: graphAttributionLabel(project), TaskID: task.ID, RevisionID: task.Revision, RunID: runID,
		StepID: checkpoint.StepID, Role: checkpoint.Role, ModelID: graphAttributionLabel(checkpoint.Model),
		SkillID: checkpoint.SkillID, SkillVersion: checkpoint.SkillVersion, SkillDigest: checkpoint.SkillDigest,
		Kind: kind, InputDigest: checkpoint.InputDigest, OutputDigest: checkpoint.OutputDigest,
		Condition: checkpoint.Condition, Failure: failure, SourceIDs: sources,
	})
}

func setCheckpointSkill(checkpoint *store.StepCheckpoint, prepared preparedExecutionGraph) {
	if prepared.graph.SkillID == "" || prepared.snapshot.SkillDigest == "" ||
		!attributionLabel.MatchString(prepared.graph.SkillID) || !attributionLabel.MatchString(prepared.snapshot.SkillVersion) {
		return
	}
	checkpoint.SkillID, checkpoint.SkillVersion, checkpoint.SkillDigest = prepared.graph.SkillID, prepared.snapshot.SkillVersion, prepared.snapshot.SkillDigest
}

func (graph preparedExecutionGraph) hasReaderOutputs() bool {
	readers := graph.graph.readers()
	if len(readers) == 1 && len(readers[0].SourceIndexes) == 0 {
		return len(graph.readerOutputs) == 0
	}
	if len(readers) == 0 || len(graph.readerOutputs) != len(readers) {
		return false
	}
	for _, reader := range readers {
		if graph.readerOutputs[reader.ID] == "" {
			return false
		}
	}
	return true
}

func (graph preparedExecutionGraph) readerCheckpoint(reader executionStep) store.StepCheckpoint {
	input, output := graph.record.Digest, digestString(graph.snapshot.EvidenceDigest)
	if len(reader.SourceIndexes) != 0 {
		input = graphDigest([]any{graph.record.Digest, reader.ID, reader.SourceIndexes})
		output = graph.readerOutputs[reader.ID]
	}
	return store.StepCheckpoint{StepID: reader.ID, Role: reader.Role, Status: "completed", Condition: reader.Accept,
		InputDigest: input, OutputDigest: output, Model: "local-evidence-reader"}
}

func freezeReaders(ctx context.Context, st *store.Store, task core.Task, graph preparedExecutionGraph, attemptID string, sources []string) error {
	if !graph.hasReaderOutputs() {
		return errGraphInputsChanged
	}
	for _, reader := range graph.graph.readers() {
		checkpoint := graph.readerCheckpoint(reader)
		if err := st.SaveStepCheckpoint(ctx, graph.record, attemptID, checkpoint); err != nil {
			return err
		}
		refs := append([]string{task.ID}, sources...)
		if len(reader.SourceIndexes) != 0 {
			refs = []string{task.ID}
			for _, index := range reader.SourceIndexes {
				refs = append(refs, "local-source-index:"+strconv.Itoa(index))
			}
		}
		if err := recordGraphEvent(ctx, st, task, attemptID, checkpoint, learning.ExecutionExecuted, "", refs); err != nil {
			return err
		}
	}
	return nil
}

func recordGraphCandidates(ctx context.Context, st *store.Store, task core.Task, runID string, step store.StepCheckpoint, candidates []skills.ExecutionCandidate) error {
	step.Condition = "eligible_catalog"
	for i, candidate := range candidates {
		if i >= 8 {
			break
		}
		if !attributionLabel.MatchString(candidate.ID) || !attributionLabel.MatchString(candidate.Version) {
			continue
		}
		step.SkillID, step.SkillVersion = candidate.ID, candidate.Version
		if err := recordGraphEvent(ctx, st, task, runID, step, learning.ExecutionCandidate, "", []string{task.ID}); err != nil {
			return err
		}
	}
	return nil
}

func recordWriterSelection(ctx context.Context, st *store.Store, task core.Task, graph preparedExecutionGraph, attemptID string, writer store.StepCheckpoint, sources []string) error {
	if err := recordGraphCandidates(ctx, st, task, attemptID, writer, graph.catalog); err != nil {
		return err
	}
	setCheckpointSkill(&writer, graph)
	if writer.SkillID == "" {
		return nil
	}
	for _, kind := range []string{learning.ExecutionSelected, learning.ExecutionLoaded} {
		if err := recordGraphEvent(ctx, st, task, attemptID, writer, kind, "", append([]string{task.ID}, sources...)); err != nil {
			return err
		}
	}
	return nil
}

func saveCloudClaimCheckpoints(ctx context.Context, st *store.Store, task core.Task, preview ExternalApprovalPreview, runID string) error {
	if err := freezeReaders(ctx, st, task, preview.execution, runID, preview.SourceRefs); err != nil {
		return err
	}
	writer := preview.execution.graph.step(roleWriter)
	checkpoint := store.StepCheckpoint{StepID: writer.ID, Role: writer.Role, Status: "running", Condition: writer.Accept,
		InputDigest: digestString(preview.Prompt), Model: preview.Model, ArtifactBase: preview.ArtifactBase}
	if err := recordWriterSelection(ctx, st, task, preview.execution, runID, checkpoint, preview.SourceRefs); err != nil {
		return err
	}
	return st.SaveStepCheckpoint(ctx, preview.execution.record, runID, checkpoint)
}

func failCloudWriter(ctx context.Context, st *store.Store, task core.Task, preview ExternalApprovalPreview, action core.Action, failure string) error {
	if preview.Step != externalDraft {
		return nil
	}
	record, err := st.GetExecutionGraph(ctx, task.ID, task.Revision)
	if err != nil || record == nil || record.Digest != preview.GraphDigest {
		return err
	}
	checkpoints, err := st.ExecutionCheckpoints(ctx, *record, action.RunID)
	if err != nil {
		return err
	}
	for _, checkpoint := range checkpoints {
		if checkpoint.Role == roleWriter && checkpoint.Status == "running" {
			checkpoint.Status, checkpoint.Condition = "failed", failure
			return st.SaveStepCheckpoint(ctx, *record, action.RunID, checkpoint)
		}
	}
	return nil
}

func saveWriterAttribution(ctx context.Context, st *store.Store, task core.Task, graph preparedExecutionGraph, runID string, checkpoint store.StepCheckpoint, condition string, sources []string) error {
	selected := checkpoint
	setCheckpointSkill(&selected, graph)
	if selected.SkillID != "" {
		if condition == "" {
			fallback := checkpoint
			fallback.Condition = "skill_unused"
			if err := recordGraphEvent(ctx, st, task, runID, fallback, learning.ExecutionFallback, "", sources); err != nil {
				return err
			}
		} else {
			checkpoint = selected
			checkpoint.Condition = condition
		}
	}
	if err := st.SaveStepCheckpoint(ctx, graph.record, runID, checkpoint); err != nil {
		return err
	}
	return recordGraphEvent(ctx, st, task, runID, checkpoint, learning.ExecutionExecuted, "", sources)
}

func saveVerifierCheckpoint(ctx context.Context, st *store.Store, task core.Task, graph preparedExecutionGraph, attemptID string, evidence core.Evidence, sources []string) error {
	step := graph.graph.step(roleVerifier)
	checkpoint := store.StepCheckpoint{
		StepID: step.ID, Role: step.Role, Status: "completed", Condition: step.Accept,
		InputDigest: evidence.InputDigest, OutputDigest: evidence.ArtifactContentSHA256, Model: "local-blind-verifier",
	}
	if evidence.Verdict == "fail" {
		checkpoint.Status = "failed"
	}
	if err := st.SaveStepCheckpoint(ctx, graph.record, attemptID, checkpoint); err != nil {
		return err
	}
	if evidence.Verdict == "fail" {
		return recordGraphEvent(ctx, st, task, attemptID, checkpoint, learning.ExecutionFailed, learning.FailureQuality, sources)
	}
	return recordGraphEvent(ctx, st, task, attemptID, checkpoint, learning.ExecutionVerified, "", sources)
}

func loadCloudPublication(ctx context.Context, st *store.Store, task core.Task, action core.Action, receipt core.ExecutionReceipt, weekly *cloudWeeklyInput) (preparedExecutionGraph, store.StepCheckpoint, error) {
	record, graph, snapshot, err := readExecutionGraph(ctx, st, task)
	if err != nil {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, err
	}
	if record == nil || record.Digest != receipt.Data["graph_digest"] {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, errGraphInputsChanged
	}
	base, err := artifactBase(ctx, st, task.ID)
	if err != nil {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, err
	}
	policies, err := st.ListPolicies(ctx, string(core.ScopePersonal), task.Scope, "task:"+task.ID)
	if err != nil {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, err
	}
	if receipt.Data["artifact_base"] != base || snapshot.PolicyDigest != graphDigest(policies) {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, errGraphInputsChanged
	}
	if snapshot.PreferenceDigest != "" {
		prefs, err := weeklyGraphPreferences(ctx, st, task, time.Now().UTC())
		if err != nil {
			return preparedExecutionGraph{}, store.StepCheckpoint{}, err
		}
		if prefs.digest() != snapshot.PreferenceDigest {
			return preparedExecutionGraph{}, store.StepCheckpoint{}, errGraphInputsChanged
		}
	}
	prepared, err := prepareExecutionGraph(ctx, st, task, snapshot, false)
	if err != nil || prepared.record.Digest != record.Digest {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, errGraphInputsChanged
	}
	if weekly != nil {
		prepared.readerOutputs = weekly.readerOutputs
	}
	if !prepared.hasReaderOutputs() {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, errGraphInputsChanged
	}
	checkpoints, err := st.ExecutionCheckpoints(ctx, *record, action.RunID)
	if err != nil {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, err
	}
	byID := make(map[string]store.StepCheckpoint, len(checkpoints))
	for _, checkpoint := range checkpoints {
		byID[checkpoint.StepID] = checkpoint
	}
	for _, reader := range graph.readers() {
		expected := prepared.readerCheckpoint(reader)
		actual := byID[reader.ID]
		if actual.Status != "completed" || actual.Role != expected.Role || actual.InputDigest != expected.InputDigest || actual.OutputDigest != expected.OutputDigest {
			return preparedExecutionGraph{}, store.StepCheckpoint{}, errGraphInputsChanged
		}
	}
	writer := byID[graph.step(roleWriter).ID]
	if writer.Status != "running" || writer.ArtifactBase != base {
		return preparedExecutionGraph{}, store.StepCheckpoint{}, errGraphInputsChanged
	}
	return prepared, writer, nil
}
