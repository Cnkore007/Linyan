package routing

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

// Router chooses an execution plan for a CapabilityRequest, explaining every exclusion.
type Router struct {
	mu         sync.RWMutex
	configured runtime.ExecutorAdapter
	adapters   []runtime.ExecutorAdapter
	gov        *governor.Governor
	ranker     *learning.Ranker
}

func NewRouter(gov *governor.Governor, ranker *learning.Ranker, adapters ...runtime.ExecutorAdapter) *Router {
	if len(adapters) == 0 {
		adapters = []runtime.ExecutorAdapter{runtime.NewLocalDeterministicAdapter("local-deterministic")}
	}
	return &Router{
		adapters: adapters,
		gov:      gov,
		ranker:   ranker,
	}
}

func (r *Router) Register(a runtime.ExecutorAdapter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adapters = append(r.adapters, a)
}

// SetConfiguredModel atomically changes the model selected in desktop settings.
func (r *Router) SetConfiguredModel(adapter runtime.ExecutorAdapter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.configured = adapter
}

func (r *Router) candidates() ([]runtime.ExecutorAdapter, runtime.ExecutorAdapter) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	adapters := append([]runtime.ExecutorAdapter(nil), r.adapters...)
	if r.configured != nil {
		adapters = append(adapters, r.configured)
	}
	return adapters, r.configured
}

func (r *Router) AdapterByID(id string) runtime.ExecutorAdapter {
	adapters, _ := r.candidates()
	for _, a := range adapters {
		if a.ID() == id {
			return a
		}
	}
	return nil
}

// Plan filters adapters by operation, locality, upload/paid/budget policy, and governor headroom,
// ALWAYS prioritizing deterministic local programs for deterministic operations.
func (r *Router) Plan(ctx context.Context, req core.CapabilityRequest) (core.ExecutionPlan, runtime.ExecutorAdapter) {
	now := time.Now().UTC()
	var excluded []core.CandidateExclusion

	type candidate struct {
		adapter runtime.ExecutorAdapter
		score   float64
	}
	var eligible []candidate

	var govStatus governor.Status
	if r.gov != nil {
		govStatus = r.gov.Status()
	}

	adapters, configured := r.candidates()
	explicitModel := runtime.IsConfiguredModel(req.PreferredEngineID)
	if explicitModel && (configured == nil || configured.ID() != req.PreferredEngineID) {
		excluded = append(excluded, core.CandidateExclusion{Candidate: req.PreferredEngineID, Reason: "所请求的模型当前未启用"})
	}
	for _, a := range adapters {
		isConfigured := runtime.IsConfiguredModel(a.ID())
		if explicitModel && (!isConfigured || a.ID() != req.PreferredEngineID) {
			continue
		}
		if a.ID() == runtime.ConfiguredExternalID && !explicitModel {
			excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "本次任务未明确选择外部模型"})
			continue
		}
		if a.ID() == runtime.ConfiguredExternalID {
			provider, ok := a.(interface {
				MatchesExternalSettings(core.CapabilityRequest) bool
			})
			if !ok || !provider.MatchesExternalSettings(req) {
				excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "外部模型设置已变更或未确认，请重新核对服务与费用"})
				continue
			}
		}
		if isConfigured && req.Deterministic {
			excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "此任务需要确定性执行"})
			continue
		}
		if !a.SupportsOperation(req.Operation) {
			excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "不支持当前操作"})
			continue
		}
		isLocal := a.LocalityVerified()
		if req.LocalOnly && !isLocal {
			excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "仅本机任务，且该路径无法证明完全本机运行"})
			continue
		}
		if !isLocal && !req.AllowUpload {
			excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "未授权外发数据"})
			continue
		}
		cost := a.EstimatedCostCents(req)
		if cost > 0 && !req.AllowPaidCall {
			excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "未授权付费调用"})
			continue
		}
		if cost > req.BudgetCapCents {
			excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "超出本次费用上限"})
			continue
		}
		if r.gov != nil && a.EstimatedMemMiB() >= 512 && (!govStatus.HeavyAllowed || govStatus.AvailableNewMiB < a.EstimatedMemMiB()) {
			excluded = append(excluded, core.CandidateExclusion{Candidate: a.ID(), Reason: "本机资源紧张或前台保护生效"})
			continue
		}

		score := 0.0
		if req.Deterministic && a.Deterministic() {
			score += 100.0
		}
		if isLocal {
			score += 20.0
		}
		if cost == 0 {
			score += 10.0
		}
		if req.PreferredEngineID != "" && a.ID() == req.PreferredEngineID {
			score += 50.0
		}
		if isConfigured && isLocal && req.PreferredEngineID == "" {
			score += 50.0
		}
		if r.ranker != nil {
			boost, _ := r.ranker.CandidateOverrideBoost(ctx, req.Scope, req.Operation, a.ID())
			score += boost
		}
		eligible = append(eligible, candidate{adapter: a, score: score})
	}

	sort.SliceStable(eligible, func(i, j int) bool {
		if eligible[i].score != eligible[j].score {
			return eligible[i].score > eligible[j].score
		}
		return eligible[i].adapter.ID() < eligible[j].adapter.ID()
	})

	if len(eligible) == 0 {
		return core.ExecutionPlan{
			ExecutionLocation: "manual",
			Decision: core.RouteDecision{
				Selected:              "none",
				Mode:                  "waiting_confirmation",
				WhyChosen:             "没有同时满足数据边界、费用上限与当前资源条件的执行路径。",
				PotentialChargeSource: "无",
				MissingItems:          []string{"合格且已授权的执行引擎"},
				ExcludedCandidates:    excluded,
				EvidenceAt:            now,
			},
			EvidenceAt: now,
		}, nil
	}

	win := eligible[0].adapter
	mode := "local_completed"
	charge := "无（本机执行）"
	if !win.LocalityVerified() {
		mode = "authorized_cloud"
		charge = "已获准的外部服务（费用估算）"
	}

	why := "优先使用本机确定性路径，数据不出本机，结果可验证。"
	if req.PreferredEngineID != "" && win.ID() == req.PreferredEngineID {
		why = "已按本次指定的执行器运行，数据与费用边界继续生效。"
	} else if runtime.IsConfiguredModel(win.ID()) && win.LocalityVerified() {
		why = "使用设置中启用的本机模型。"
	} else if !win.LocalityVerified() {
		why = "本机路径不可用且已获授权使用云端处理。"
	}

	return core.ExecutionPlan{
		EngineID:          win.ID(),
		ComponentVersion:  win.Version(),
		ExecutionLocation: win.Locality(),
		EstimatedMemMiB:   win.EstimatedMemMiB(),
		CostUpperCents:    win.EstimatedCostCents(req),
		Decision: core.RouteDecision{
			Selected:              win.ID(),
			Mode:                  mode,
			WhyChosen:             why,
			PotentialChargeSource: charge,
			ExcludedCandidates:    excluded,
			EstimatedCostCents:    win.EstimatedCostCents(req),
			EvidenceAt:            now,
		},
		EvidenceAt: now,
	}, win
}
