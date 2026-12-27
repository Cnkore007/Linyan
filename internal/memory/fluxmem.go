package memory

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

// RecallQuery specifies a scope-bounded FluxMem retrieval request.
type RecallQuery struct {
	Scope            string
	Query            string
	IncludePersonal  bool
	IncludeUnconfirm bool
	SkipRules        bool
	Limit            int
	Now              time.Time
}

// RecallResult separates semantic facts, episodic experiences, and distilled procedures.
type RecallResult struct {
	Rules      []core.MemoryNode `json:"rules,omitempty"`
	Semantic   []core.MemoryNode `json:"semantic"`
	Episodic   []core.MemoryNode `json:"episodic"`
	Procedural []core.MemoryNode `json:"procedural"`
	Edges      []core.MemoryEdge `json:"edges"`
	AllNodes   []core.MemoryNode `json:"all_nodes"`
}

// Service implements FluxMem three-layer memory with strict scope filtering,
// GroundEdge / DistillEdge traversal, revision/revocation edges, and clean forgetting.
type Service struct {
	store *store.Store
}

// New creates a FluxMem service backed by st.
func New(st *store.Store) *Service {
	return &Service{store: st}
}

func (s *Service) AddNode(ctx context.Context, n core.MemoryNode) (core.MemoryNode, error) {
	if n.ID == "" {
		n.ID = store.NewID("mem")
	}
	if n.Scope == "" {
		n.Scope = string(core.ScopePersonal)
	}
	if n.Kind == "" {
		n.Kind = core.MemorySemantic
	}
	if n.Version <= 0 {
		n.Version = 1
	}
	if n.Confidence <= 0 {
		n.Confidence = 1.0
	}
	now := time.Now().UTC()
	if n.CreatedAt.IsZero() {
		n.CreatedAt = now
	}
	n.UpdatedAt = now
	if err := s.store.UpsertMemoryNode(ctx, n); err != nil {
		return core.MemoryNode{}, err
	}
	return n, nil
}

func (s *Service) AddEdge(ctx context.Context, e core.MemoryEdge) (core.MemoryEdge, error) {
	if e.ID == "" {
		e.ID = store.NewID("edge")
	}
	if e.Version <= 0 {
		e.Version = 1
	}
	if e.Weight <= 0 {
		e.Weight = 1.0
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	if err := s.store.UpsertMemoryEdge(ctx, e); err != nil {
		return core.MemoryEdge{}, err
	}
	return e, nil
}

// RecordUserCorrection logs an episodic correction. It promotes the correction
// into an active long-term semantic rule ONLY when explicitUserConfirm is true;
// otherwise it places a suggestion in the "等你处理" queue.
func (s *Service) RecordUserCorrection(
	ctx context.Context,
	taskID, scope, episodeText, artifactID, sourceRef string,
	explicitUserConfirm bool,
	ruleText string,
) (episode core.MemoryNode, promoted *core.MemoryNode, suggestion *core.WaitingItem, err error) {
	episodeText = strings.TrimSpace(episodeText)
	if episodeText == "" {
		return core.MemoryNode{}, nil, nil, errors.New("修正内容不能为空")
	}
	if scope == "" {
		scope = string(core.ScopePersonal)
	}
	ruleBody := strings.TrimSpace(ruleText)
	if ruleBody == "" {
		ruleBody = episodeText
	}
	err = s.store.Transaction(ctx, func(tx *store.Store) error {
		svc := New(tx)
		var err error
		episode, err = svc.AddNode(ctx, core.MemoryNode{
			Kind: core.MemoryEpisodic, Scope: scope, Title: "用户修正记录", Text: episodeText,
			Source: sourceRef, ArtifactID: artifactID, Confirmed: true, Result: "user_corrected",
		})
		if err != nil {
			return err
		}
		if explicitUserConfirm {
			rule, err := svc.addConfirmedRule(ctx, scope, ruleBody, sourceRef, &episode)
			promoted = &rule
			return err
		}
		suggestion = &core.WaitingItem{
			ID: correctionWaitingPrefix + episode.ID, TaskID: taskID, Scope: scope,
			Kind: "confirm_preference", Title: "是否记住这次修正为该范围的长期规则？",
			Detail: ruleBody, CreatedAt: time.Now().UTC(),
		}
		return tx.UpsertWaitingItem(ctx, *suggestion)
	})
	if err != nil {
		return core.MemoryNode{}, nil, nil, err
	}
	return episode, promoted, suggestion, nil
}

// Forget removes a memory node, its edges, FTS5 index entries, and derived feedback.
func (s *Service) Forget(ctx context.Context, nodeID, reason string) error {
	return s.store.ForgetMemoryNode(ctx, nodeID, reason)
}

// Recall retrieves memories strictly bounded by scope, excluding revoked,
// superseded, expired, and tombstoned nodes, then expands GroundEdge and DistillEdge.
func (s *Service) Recall(ctx context.Context, q RecallQuery) (RecallResult, error) {
	now := q.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}

	allowedScopes := []string{q.Scope}
	if q.IncludePersonal && q.Scope != string(core.ScopePersonal) {
		allowedScopes = append(allowedScopes, string(core.ScopePersonal))
	}
	scopeSet := make(map[string]struct{}, len(allowedScopes))
	for _, sc := range allowedScopes {
		scopeSet[sc] = struct{}{}
	}

	allEdges, err := s.store.ListMemoryEdges(ctx)
	if err != nil {
		return RecallResult{}, err
	}

	// Nodes targeted by active SupersedesEdge or RevokesEdge are excluded.
	blocked := make(map[string]struct{})
	for _, e := range allEdges {
		if e.Type == core.EdgeSupersedes || e.Type == core.EdgeRevokes {
			blocked[e.ToID] = struct{}{}
		}
	}

	tombstones, err := s.store.ListTombstones(ctx)
	if err != nil {
		return RecallResult{}, err
	}
	for _, t := range tombstones {
		blocked[t.NodeID] = struct{}{}
	}

	// Collect all nodes within authorized scopes first (hard scope gate).
	nodeByID := make(map[string]core.MemoryNode)
	for _, sc := range allowedScopes {
		list, err := s.store.ListMemoryNodes(ctx, sc)
		if err != nil {
			return RecallResult{}, err
		}
		for _, n := range list {
			if _, isBlocked := blocked[n.ID]; isBlocked {
				continue
			}
			if n.RevokedAt != nil || n.SupersededBy != "" {
				continue
			}
			if n.ExpiresAt != nil && now.After(*n.ExpiresAt) {
				continue
			}
			if !q.IncludeUnconfirm && !n.Confirmed {
				continue
			}
			if q.SkipRules && isExplicitRule(n) {
				continue
			}
			nodeByID[n.ID] = n
		}
	}

	selectedIDs := make(map[string]struct{})
	var selectedOrder []string
	selectID := func(id string) {
		if _, exists := selectedIDs[id]; !exists {
			selectedIDs[id] = struct{}{}
			selectedOrder = append(selectedOrder, id)
		}
	}
	if strings.TrimSpace(q.Query) == "" {
		ids := slices.Sorted(maps.Keys(nodeByID))
		for _, id := range ids[:min(len(ids), limit)] {
			selectID(id)
		}
	} else {
		hits, err := s.store.SearchMemoryFTSFiltered(ctx, allowedScopes, q.Query, limit, func(id string) bool {
			_, eligible := nodeByID[id]
			return eligible
		})
		if err != nil {
			return RecallResult{}, err
		}
		for _, id := range hits {
			selectID(id)
		}
	}

	// Expand GroundEdge and DistillEdge strictly inside authorized scope.
	var usedEdges []core.MemoryEdge
	for pass := 0; pass < 2; pass++ {
		for _, e := range allEdges {
			if e.Type != core.EdgeGround && e.Type != core.EdgeDistill {
				continue
			}
			fromN, fromOK := nodeByID[e.FromID]
			toN, toOK := nodeByID[e.ToID]
			if !fromOK || !toOK {
				continue
			}
			if _, ok := scopeSet[fromN.Scope]; !ok {
				continue
			}
			if _, ok := scopeSet[toN.Scope]; !ok {
				continue
			}
			_, fromSel := selectedIDs[e.FromID]
			_, toSel := selectedIDs[e.ToID]
			if fromSel || toSel {
				selectID(e.FromID)
				selectID(e.ToID)
				usedEdges = appendUniqueEdge(usedEdges, e)
			}
		}
	}

	var res RecallResult
	for _, id := range selectedOrder {
		n := nodeByID[id]
		res.AllNodes = append(res.AllNodes, n)
		switch n.Kind {
		case core.MemorySemantic:
			res.Semantic = append(res.Semantic, n)
		case core.MemoryEpisodic:
			res.Episodic = append(res.Episodic, n)
		case core.MemoryProcedural:
			res.Procedural = append(res.Procedural, n)
		}
	}
	res.Edges = usedEdges
	return res, nil
}

func appendUniqueEdge(list []core.MemoryEdge, e core.MemoryEdge) []core.MemoryEdge {
	for _, existing := range list {
		if existing.ID == e.ID {
			return list
		}
	}
	return append(list, e)
}
