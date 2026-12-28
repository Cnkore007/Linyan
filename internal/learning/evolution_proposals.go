package learning

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
)

var (
	ErrEvolutionProposalOutput = errors.New("本机模型未返回受支持的复盘提案")
	ErrEvolutionProposalPermit = errors.New("提案已使用、过期或所选周报已变化，请重新预览")
	ErrEvolutionProposalBusy   = errors.New("本机待处理的复盘提案已满，请稍后再试")
)

const (
	ProposalGeneral = "general"
	ProposalDomain  = "domain"

	ProposalKeepBaseline       = "keep_baseline"
	ProposalReviewRisks        = "review_risks"
	ProposalReviewEvidence     = "review_evidence"
	ProposalRiskFirst          = "risk_first"
	ProposalPreferLocalWriter  = "prefer_local_writer"
	ProposalReuseAdoptedLayout = "reuse_adopted_layout"

	EvolutionProposalTTL      = 10 * time.Minute
	EvolutionProposalCapacity = 24
	maxEvolutionProposalBytes = 4096
)

// EvolutionProposalEvidence is the complete model-visible input for a replay
// proposal. Only aggregate counts from the admitted development group belong here.
type EvolutionProposalEvidence struct {
	DevelopmentCases         int `json:"development_cases"`
	VerificationCases        int `json:"verification_cases"`
	ReworkCases              int `json:"rework_cases"`
	CorrectionCases          int `json:"correction_cases,omitempty"`
	RiskFirstCorrectionCases int `json:"risk_first_correction_cases,omitempty"`
	ChangeRows               int `json:"change_rows"`
	PendingRows              int `json:"pending_rows"`
	ConflictRows             int `json:"conflict_rows"`
	CheckedJobs              int `json:"checked_jobs"`
	ReleaseReceipts          int `json:"release_receipts"`
}

type EvolutionProposal struct {
	Kind      string `json:"kind"`
	Type      string `json:"type"`
	Operation string `json:"operation"`
	Digest    string `json:"digest"`
}

type proposalOperation struct {
	Type        string `json:"type"`
	Operation   string `json:"operation"`
	Description string `json:"description"`
}

var proposalOperations = [...]proposalOperation{
	{"no_change", ProposalKeepBaseline, "Keep the current behavior."},
	{WorkflowCandidate, ProposalReviewRisks, "Annotate pending release receipts and source conflicts."},
	{WorkflowCandidate, ProposalReviewEvidence, "Report counts of verified jobs and release receipts."},
	{"skill_revision", ProposalRiskFirst, "Present risk evidence before routine progress in the draft."},
	{"route_preference", ProposalPreferLocalWriter, "Prefer the local weekly writer when already allowed."},
	{"scoped_memory", ProposalReuseAdoptedLayout, "Suggest a previously adopted layout within the same scope."},
}

func (e EvolutionProposalEvidence) Prompt() string {
	stats, _ := json.Marshal(e)
	operations, _ := json.Marshal(proposalOperations)
	return `Propose two bounded improvements for weekly report replay. Use the general slot for a broadly applicable change and the domain slot for a weekly-report-specific change. Choose keep_baseline when the evidence does not support a change.
Return exactly one JSON object matching {"general":{"type":"...","operation":"..."},"domain":{"type":"...","operation":"..."}}. Use only the type and operation pairs below. Do not include any other fields or Markdown.
Allowed choices: ` + string(operations) + `
Aggregate development evidence: ` + string(stats)
}

// ParseEvolutionProposals accepts only exact, unique fields and matching enum
// pairs. The digest and kind are assigned by the application.
func ParseEvolutionProposals(raw string) ([]EvolutionProposal, error) {
	if len(raw) > maxEvolutionProposalBytes {
		return nil, ErrEvolutionProposalOutput
	}
	object, ok := exactProposalObject(raw, ProposalGeneral, ProposalDomain)
	if !ok {
		return nil, ErrEvolutionProposalOutput
	}
	proposals := make([]EvolutionProposal, 0, 2)
	for _, kind := range []string{ProposalGeneral, ProposalDomain} {
		pair, ok := exactProposalObject(string(object[kind]), "type", "operation")
		if !ok {
			return nil, ErrEvolutionProposalOutput
		}
		var p EvolutionProposal
		if json.Unmarshal(pair["type"], &p.Type) != nil || json.Unmarshal(pair["operation"], &p.Operation) != nil || !p.allowedPair() {
			return nil, ErrEvolutionProposalOutput
		}
		p.Kind = kind
		p.Digest = p.digest()
		proposals = append(proposals, p)
	}
	return proposals, nil
}

func exactProposalObject(raw string, first, second string) (map[string]json.RawMessage, bool) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return nil, false
	}
	values := make(map[string]json.RawMessage, 2)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil || (key != first && key != second) {
			return nil, false
		}
		name := key.(string)
		if _, exists := values[name]; exists {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, false
		}
		values[name] = value
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') || len(values) != 2 {
		return nil, false
	}
	_, err = decoder.Token()
	return values, errors.Is(err, io.EOF)
}

func (p EvolutionProposal) allowedPair() bool {
	for _, operation := range proposalOperations {
		if p.Type == operation.Type && p.Operation == operation.Operation {
			return true
		}
	}
	return false
}

func (p EvolutionProposal) digest() string {
	return ExecutionDigest([]byte("weekly-evolution-proposal-v1:" + p.Kind + ":" + p.Type + ":" + p.Operation))
}

type evolutionProposalPermit struct {
	binding   string
	proposals [2]EvolutionProposal
	expiresAt time.Time
}

// EvolutionProposalPermits holds single-use, process-local authorizations to
// use a prepared proposal during replay of its exact frozen sample.
type EvolutionProposalPermits struct {
	mu      sync.Mutex
	permits map[string]evolutionProposalPermit
}

func (p *EvolutionProposalPermits) Issue(binding string, proposals []EvolutionProposal) (string, time.Time, error) {
	if binding == "" || len(proposals) != 2 || proposals[0].Kind != ProposalGeneral || proposals[1].Kind != ProposalDomain {
		return "", time.Time{}, ErrEvolutionProposalOutput
	}
	for _, proposal := range proposals {
		if !proposal.allowedPair() || proposal.Digest != proposal.digest() {
			return "", time.Time{}, ErrEvolutionProposalOutput
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now().UTC()
	for token, permit := range p.permits {
		if !now.Before(permit.expiresAt) {
			delete(p.permits, token)
		}
	}
	if len(p.permits) >= EvolutionProposalCapacity {
		return "", time.Time{}, ErrEvolutionProposalBusy
	}
	if p.permits == nil {
		p.permits = make(map[string]evolutionProposalPermit)
	}
	token, expires := rand.Text(), now.Add(EvolutionProposalTTL)
	p.permits[token] = evolutionProposalPermit{binding: binding, proposals: [2]EvolutionProposal(proposals), expiresAt: expires}
	return token, expires, nil
}

func (p *EvolutionProposalPermits) Take(token, binding string) ([]EvolutionProposal, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	permit, ok := p.permits[token]
	if !ok || !time.Now().Before(permit.expiresAt) {
		delete(p.permits, token)
		return nil, ErrEvolutionProposalPermit
	}
	if permit.binding != binding {
		return nil, ErrEvolutionProposalPermit
	}
	delete(p.permits, token)
	return permit.proposals[:], nil
}
