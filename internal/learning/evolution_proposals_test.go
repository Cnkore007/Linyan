package learning

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const validProposalOutput = `{"general":{"type":"skill_revision","operation":"risk_first"},"domain":{"type":"scoped_memory","operation":"reuse_adopted_layout"}}`

func TestEvolutionProposalsRequireExactEnumPairs(t *testing.T) {
	proposals, err := ParseEvolutionProposals(validProposalOutput)
	if err != nil || len(proposals) != 2 || proposals[0].Kind != ProposalGeneral || proposals[1].Kind != ProposalDomain ||
		proposals[0].Digest == "" || proposals[0].Digest == proposals[1].Digest {
		t.Fatalf("proposals %+v, error %v", proposals, err)
	}
	for _, raw := range []string{
		"```json\n" + validProposalOutput + "\n```",
		validProposalOutput + ` {}`,
		strings.Replace(validProposalOutput, `"general":`, `"General":`, 1),
		strings.Replace(validProposalOutput, `"type":"skill_revision"`, `"type":"skill_revision","type":"skill_revision"`, 1),
		strings.Replace(validProposalOutput, `"type":"skill_revision"`, `"type":"skill_revision","prompt":"executable instructions"`, 1),
		strings.Replace(validProposalOutput, `"type":"skill_revision"`, `"type":"skill_revision","digest":"forged"`, 1),
		strings.Replace(validProposalOutput, "risk_first", "reuse_adopted_layout", 1),
		strings.Replace(validProposalOutput, `"risk_first"`, "null", 1),
		validProposalOutput + strings.Repeat(" ", maxEvolutionProposalBytes),
	} {
		if result, err := ParseEvolutionProposals(raw); !errors.Is(err, ErrEvolutionProposalOutput) || result != nil {
			t.Fatalf("unexpected acceptance: %+v, %v, for %.180q", result, err, raw)
		}
	}
}

func TestEvolutionProposalPermitBoundAndSingleUse(t *testing.T) {
	proposals, err := ParseEvolutionProposals(validProposalOutput)
	if err != nil {
		t.Fatal(err)
	}
	var permits EvolutionProposalPermits
	token, expires, err := permits.Issue("exact-admitted-sample", proposals)
	if err != nil || token == "" || !expires.After(time.Now()) {
		t.Fatalf("permit %q, %v, %v", token, expires, err)
	}
	if _, err := permits.Take(token, "different-sample"); !errors.Is(err, ErrEvolutionProposalPermit) {
		t.Fatalf("mismatched permit: %v", err)
	}
	proposals[0].Operation = ProposalKeepBaseline
	if _, _, err := permits.Issue("exact-admitted-sample", proposals); !errors.Is(err, ErrEvolutionProposalOutput) {
		t.Fatalf("changed verified proposal accepted: %v", err)
	}
	var used atomic.Int32
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			result, err := permits.Take(token, "exact-admitted-sample")
			if err == nil && len(result) == 2 && result[0].Operation == ProposalRiskFirst {
				used.Add(1)
			} else if !errors.Is(err, ErrEvolutionProposalPermit) {
				t.Errorf("permit result %+v, error %v", result, err)
			}
		})
	}
	wait.Wait()
	if used.Load() != 1 {
		t.Fatalf("permit used %d times", used.Load())
	}
	permits.permits["expired"] = evolutionProposalPermit{binding: "exact-admitted-sample", expiresAt: time.Now().Add(-time.Second)}
	if _, err := permits.Take("expired", "exact-admitted-sample"); !errors.Is(err, ErrEvolutionProposalPermit) {
		t.Fatalf("expired permit accepted: %v", err)
	}
}
