package memory

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

// PinnedRef locks an artifact to an exact version and SHA-256 digest during verification,
// whereas normal drafting may follow the latest mutable version.
type PinnedRef struct {
	ArtifactID    string `json:"artifact_id"`
	Version       int    `json:"version"`
	ContentSHA256 string `json:"content_sha256"`
	Locked        bool   `json:"locked"`
}

// PinArtifact creates an immutable verification reference to an artifact version.
func PinArtifact(a core.Artifact) PinnedRef {
	return PinnedRef{
		ArtifactID:    a.ID,
		Version:       a.Version,
		ContentSHA256: a.ContentSHA256,
		Locked:        true,
	}
}

// VerifyPin checks that an artifact still matches a locked PinnedRef.
func VerifyPin(ref PinnedRef, a core.Artifact) bool {
	if !ref.Locked {
		return true
	}
	return ref.ArtifactID == a.ID && ref.Version == a.Version && ref.ContentSHA256 == a.ContentSHA256
}

// ConsolidateOptions configures offline FluxMem consolidation.
type ConsolidateOptions struct {
	ProposeProcedural bool `json:"propose_procedural"`
}

// ConsolidationReport summarizes offline deduplication and PEMS-style stability stats.
// StabilityScore reflects convergence ONLY — never held-out task effectiveness.
type ConsolidationReport struct {
	Scope               string   `json:"scope"`
	DeduplicatedCount   int      `json:"deduplicated_count"`
	EpisodeCount        int      `json:"episode_count"`
	AcceptedCount       int      `json:"accepted_count"`
	CounterexampleCount int      `json:"counterexample_count"`
	StabilityScore      float64  `json:"stability_score"`
	EffectivenessNote   string   `json:"effectiveness_note"`
	ProposedWaitingIDs  []string `json:"proposed_waiting_ids,omitempty"`
}

// Consolidate performs offline, zero-cost, strictly scoped maintenance:
// 1. Deduplicates identical confirmed semantic nodes in the same scope via SupersedesEdge.
// 2. Computes a PEMS-style stability metric from episodic accepted/counterexample records.
// 3. Optionally submits candidate procedural rules into "等你处理" without auto-activating permissions.
func (s *Service) Consolidate(ctx context.Context, scope string, opts ConsolidateOptions) (ConsolidationReport, error) {
	if scope == "" {
		scope = string(core.ScopePersonal)
	}
	nodes, err := s.store.ListMemoryNodes(ctx, scope)
	if err != nil {
		return ConsolidationReport{}, err
	}
	edges, err := s.store.ListMemoryEdges(ctx)
	if err != nil {
		return ConsolidationReport{}, err
	}
	alreadySuperseded := make(map[string]bool)
	for _, e := range edges {
		if e.Type == core.EdgeSupersedes || e.Type == core.EdgeRevokes {
			alreadySuperseded[e.ToID] = true
		}
	}

	rep := ConsolidationReport{
		Scope:             scope,
		EffectivenessNote: "PEMS 稳定性仅反映记录收敛程度，不代表留出任务有效性；正式启用前须经离线回放验证。",
	}

	// 1. Deduplicate identical normalized text within the EXACT same scope.
	canonicalByText := make(map[string]core.MemoryNode)
	var episodes []core.MemoryNode
	var counterexamples []string

	for _, n := range nodes {
		if n.RevokedAt != nil || n.SupersededBy != "" || alreadySuperseded[n.ID] {
			continue
		}
		if n.Kind == core.MemoryEpisodic {
			episodes = append(episodes, n)
			switch n.Result {
			case "accepted":
				rep.AcceptedCount++
			case "failed", "rejected":
				rep.CounterexampleCount++
				counterexamples = append(counterexamples, n.Text)
			}
			continue
		}
		if n.Kind != core.MemorySemantic || !n.Confirmed || isExplicitRule(n) {
			continue
		}
		norm := normalizeMemoryText(n.Text)
		if norm == "" {
			continue
		}
		if keeper, exists := canonicalByText[norm]; exists {
			// Link older/duplicate node as superseded by keeper (never delete across scopes).
			_, err := s.AddEdge(ctx, core.MemoryEdge{
				FromID: keeper.ID,
				ToID:   n.ID,
				Type:   core.EdgeSupersedes,
			})
			if err == nil {
				alreadySuperseded[n.ID] = true
				rep.DeduplicatedCount++
			}
		} else {
			canonicalByText[norm] = n
		}
	}

	rep.EpisodeCount = len(episodes)
	if rep.EpisodeCount > 0 {
		totalJudged := rep.AcceptedCount + rep.CounterexampleCount
		if totalJudged > 0 {
			rep.StabilityScore = float64(rep.AcceptedCount) / float64(totalJudged)
		} else {
			rep.StabilityScore = 0.5
		}
	}

	// 2. Propose procedural candidate via waiting queue (requires explicit user approval).
	if opts.ProposeProcedural && rep.AcceptedCount >= 2 {
		detail := fmt.Sprintf("基于 %s 范围内 %d 条经历（含 %d 条反例）整理的候选程序规则。启用前须经离线回放确认，不会自动扩大权限。",
			scope, rep.EpisodeCount, rep.CounterexampleCount)
		if len(counterexamples) > 0 {
			detail += " 保留反例：" + strings.Join(counterexamples, "；")
		}
		wait := core.WaitingItem{
			ID:        store.NewID("wait"),
			Scope:     scope,
			Kind:      "confirm_preference",
			Title:     "离线整理发现可复用的候选程序规则",
			Detail:    detail,
			CreatedAt: time.Now().UTC(),
		}
		if err := s.store.UpsertWaitingItem(ctx, wait); err != nil {
			return rep, err
		}
		rep.ProposedWaitingIDs = append(rep.ProposedWaitingIDs, wait.ID)
	}

	return rep, nil
}

func normalizeMemoryText(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "　", "")
	return s
}
