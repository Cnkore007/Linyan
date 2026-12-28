package eval

import (
	"context"
	"encoding/json"

	"github.com/Cnkore007/Linyan/internal/core"

	"github.com/Cnkore007/Linyan/internal/learning"
)

func exactReplayAdoption(events []learning.ExecutionEvent, task core.Task, artifact core.Artifact) *learning.ExecutionEvent {
	var newest *learning.ExecutionEvent
	for i := range events {
		event := &events[i]
		if event.TaskID != task.ID || event.RevisionID != task.Revision || event.Role != "user" ||
			(event.Kind != learning.ExecutionAdopted && event.Kind != learning.ExecutionRevoked) {
			continue
		}
		if newest == nil || event.CreatedAt.After(newest.CreatedAt) {
			newest = event
		}
	}
	if newest != nil && newest.Kind == learning.ExecutionAdopted && newest.OutputDigest == artifact.ContentSHA256 {
		return newest
	}
	return nil
}

func replayProposalBinding(project string, batch replayBatch) (string, error) {
	manifest, err := replayManifest(batch.inputs)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(struct {
		Project, Customer, Program string
		Manifest                   []frozenReplayInput
		Evidence                   learning.EvolutionProposalEvidence
	}{project, batch.customer, learning.WeeklyProgramVersion, manifest, replayProposalEvidence(batch)})
	if err != nil {
		return "", err
	}
	return learning.ExecutionDigest(encoded), nil
}

// PrepareWeeklyProposal returns only aggregate, allowlisted development data.
// The opaque binding includes the holdout selection for later consent checking.
func (h *Harness) PrepareWeeklyProposal(ctx context.Context, req ReplayRequest) (learning.EvolutionProposalEvidence, string, error) {
	batch, err := h.readReplayInputs(ctx, req)
	if err != nil {
		return learning.EvolutionProposalEvidence{}, "", err
	}
	binding, err := replayProposalBinding(req.ProjectID, batch)
	if err != nil {
		return learning.EvolutionProposalEvidence{}, "", err
	}
	return replayProposalEvidence(batch), binding, nil
}

func replayProposalEvidence(batch replayBatch) learning.EvolutionProposalEvidence {
	var evidence learning.EvolutionProposalEvidence
	for _, in := range batch.inputs {
		if in.holdout {
			continue
		}
		evidence.DevelopmentCases++
		if in.repeatedCorrection {
			evidence.CorrectionCases++
			if in.correctedLayout == "risks_first" {
				evidence.RiskFirstCorrectionCases++
			}
		}
		switch in.trigger {
		case "verification":
			evidence.VerificationCases++
		case "rework":
			evidence.ReworkCases++
		}
		for _, fact := range in.sample.Facts {
			evidence.ChangeRows++
			if !fact.Released {
				evidence.PendingRows++
			}
			if fact.Conflict {
				evidence.ConflictRows++
			}
			evidence.CheckedJobs += fact.Checks
			evidence.ReleaseReceipts += fact.Receipts
		}
	}
	return evidence
}

// ReplayWeeklyWithProposals resolves the host-local permit against freshly
// frozen facts, then evaluates the operations outside the production store.
func (h *Harness) ReplayWeeklyWithProposals(ctx context.Context, req ReplayRequest, resolve func(token, binding string) ([]learning.EvolutionProposal, error)) (ReplayRecord, error) {
	if req.ProposalToken == "" {
		return h.ReplayWeekly(ctx, req)
	}
	if !req.Confirmed {
		return ReplayRecord{}, ErrReplayConsent
	}
	batch, err := h.readReplayInputs(ctx, req)
	if err != nil {
		return ReplayRecord{}, err
	}
	binding, err := replayProposalBinding(req.ProjectID, batch)
	if err != nil {
		return ReplayRecord{}, err
	}
	proposals, err := resolve(req.ProposalToken, binding)
	if err != nil {
		return ReplayRecord{}, err
	}
	return h.savePairedReplay(ctx, req.ProjectID, batch, proposals)
}
