package api

import (
	"context"
	"crypto/rand"
	"errors"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
	"github.com/Cnkore007/Linyan/internal/store"
)

const evolutionProposalTimeout = 75 * time.Second

var errEvolutionProposalModel = errors.New("请选择当前本机运行时提供的模型")

type evolutionProposalModel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type evolutionProposalPreview struct {
	request   eval.ReplayRequest
	binding   string
	evidence  learning.EvolutionProposalEvidence
	local     modelsettings.Local
	model     evolutionProposalModel
	expiresAt time.Time
}

type evolutionProposalState struct {
	settings *modelsettings.Service
	permits  learning.EvolutionProposalPermits
	mu       sync.Mutex
	previews map[string]evolutionProposalPreview
}

func (s *Server) registerEvolutionProposalRoutes() {
	s.mux.HandleFunc("GET /api/evolution/proposals/models", s.handleEvolutionProposalModels)
	s.mux.HandleFunc("POST /api/evolution/proposals/preview", s.handleEvolutionProposalPreview)
	s.mux.HandleFunc("POST /api/evolution/proposals", s.handleEvolutionProposalGenerate)
}

func (s *Server) takeEvolutionProposals(token, binding string) ([]learning.EvolutionProposal, error) {
	return s.evolutionProposals.permits.Take(token, binding)
}

func (p *evolutionProposalState) models(ctx context.Context) (modelsettings.Local, []evolutionProposalModel) {
	models := []evolutionProposalModel{}
	if p.settings == nil {
		return modelsettings.Local{}, models
	}
	_, local := p.settings.LocalSnapshot()
	cfg := local.RuntimeConfig()
	cfg.Model = ""
	probe := device.ProbeLocalRuntime(ctx, cfg)
	if probe.Status != device.RuntimeStatusAvailable || !probe.LocalityVerified {
		return local, models
	}
	seen := make(map[string]bool)
	for _, model := range probe.AvailableModels {
		if model == "" || len(model) > 256 || strings.TrimSpace(model) != model || seen[model] {
			continue
		}
		seen[model] = true
		id := learning.ExecutionDigest([]byte("weekly-proposal-model-v1\x00" + probe.Runtime + "\x00" + probe.Endpoint + "\x00" + model))
		models = append(models, evolutionProposalModel{ID: id, Label: model})
	}
	return local, models
}

func (s *Server) handleEvolutionProposalModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireHostLocalRequest(w, r) {
		return
	}
	_, models := s.evolutionProposals.models(r.Context())
	writeJSON(w, http.StatusOK, struct {
		Models []evolutionProposalModel `json:"models"`
	}{models})
}

func readEvolutionProposalJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "复盘提案请求需要 application/json")
		return false
	}
	return readEvolutionJSON(w, r, target)
}

func (s *Server) handleEvolutionProposalPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireHostLocalRequest(w, r) {
		return
	}
	var input struct {
		ProjectID          string         `json:"project_id"`
		DevelopmentTaskIDs []string       `json:"development_task_ids"`
		HoldoutTaskIDs     []string       `json:"holdout_task_ids"`
		ExpectedRevisions  map[string]int `json:"expected_revisions"`
		ModelID            string         `json:"model_id"`
	}
	if !readEvolutionProposalJSON(w, r, &input) {
		return
	}
	if input.ModelID == "" {
		writeEvolutionProposalError(w, errEvolutionProposalModel)
		return
	}
	request := eval.ReplayRequest{
		ProjectID: input.ProjectID, DevelopmentTaskIDs: input.DevelopmentTaskIDs,
		HoldoutTaskIDs: input.HoldoutTaskIDs, ExpectedRevisions: input.ExpectedRevisions,
	}
	evidence, binding, err := s.evalH.PrepareWeeklyProposal(r.Context(), request)
	if err != nil {
		writeEvolutionProposalError(w, err)
		return
	}
	local, models := s.evolutionProposals.models(r.Context())
	for _, model := range models {
		if model.ID != input.ModelID {
			continue
		}
		preview := evolutionProposalPreview{request: request, binding: binding, evidence: evidence, local: local, model: model}
		token, expires, err := s.evolutionProposals.issuePreview(preview)
		if err != nil {
			writeEvolutionProposalError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			PreviewToken string                             `json:"preview_token"`
			ExpiresAt    time.Time                          `json:"expires_at"`
			ModelID      string                             `json:"model_id"`
			Evidence     learning.EvolutionProposalEvidence `json:"evidence"`
		}{token, expires, model.ID, evidence})
		return
	}
	writeEvolutionProposalError(w, errEvolutionProposalModel)
}

func (s *Server) handleEvolutionProposalGenerate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireHostLocalRequest(w, r) {
		return
	}
	var input struct {
		PreviewToken string `json:"preview_token"`
		Confirmed    bool   `json:"confirmed"`
	}
	if !readEvolutionProposalJSON(w, r, &input) {
		return
	}
	if !input.Confirmed {
		writeErr(w, http.StatusForbidden, "请单独确认使用所选本机模型生成复盘提案")
		return
	}
	preview, ok := s.evolutionProposals.preview(input.PreviewToken, false)
	if !ok {
		writeEvolutionProposalError(w, learning.ErrEvolutionProposalPermit)
		return
	}
	if !s.evolutionProposalCurrent(r.Context(), preview) {
		s.evolutionProposals.preview(input.PreviewToken, true)
		writeEvolutionProposalError(w, learning.ErrEvolutionProposalPermit)
		return
	}
	reservation := store.NewID("rsi-proposal-admit")
	if s.gov == nil || !s.gov.TryAdmit(reservation, 2048, governor.WorkHeavy).Admitted {
		writeErr(w, http.StatusConflict, "前台空闲后可重新生成本机复盘提案")
		return
	}
	defer s.gov.Release(reservation)
	if _, ok := s.evolutionProposals.preview(input.PreviewToken, true); !ok {
		writeEvolutionProposalError(w, learning.ErrEvolutionProposalPermit)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), evolutionProposalTimeout)
	defer cancel()
	cfg := preview.local.RuntimeConfig()
	cfg.Model, cfg.Timeout = preview.model.Label, evolutionProposalTimeout
	raw, err := device.GenerateLocal(ctx, cfg, preview.evidence.Prompt())
	if err != nil {
		writeErr(w, http.StatusBadGateway, "所选本机模型未完成复盘提案")
		return
	}
	candidates, err := learning.ParseEvolutionProposals(raw)
	if err != nil {
		writeEvolutionProposalError(w, err)
		return
	}
	if !s.evolutionProposalCurrent(r.Context(), preview) {
		writeEvolutionProposalError(w, learning.ErrEvolutionProposalPermit)
		return
	}
	token, expires, err := s.evolutionProposals.permits.Issue(preview.binding, candidates)
	if err != nil {
		writeEvolutionProposalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ProposalToken string                       `json:"proposal_token"`
		ExpiresAt     time.Time                    `json:"expires_at"`
		Candidates    []learning.EvolutionProposal `json:"candidates"`
	}{token, expires, candidates})
}

func (s *Server) evolutionProposalCurrent(ctx context.Context, preview evolutionProposalPreview) bool {
	if s.evolutionProposals.settings == nil {
		return false
	}
	_, local := s.evolutionProposals.settings.LocalSnapshot()
	if local != preview.local {
		return false
	}
	evidence, binding, err := s.evalH.PrepareWeeklyProposal(ctx, preview.request)
	return err == nil && binding == preview.binding && evidence == preview.evidence
}

func (p *evolutionProposalState) issuePreview(preview evolutionProposalPreview) (string, time.Time, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now().UTC()
	for token, saved := range p.previews {
		if !now.Before(saved.expiresAt) {
			delete(p.previews, token)
		}
	}
	if len(p.previews) >= learning.EvolutionProposalCapacity {
		return "", time.Time{}, learning.ErrEvolutionProposalBusy
	}
	if p.previews == nil {
		p.previews = make(map[string]evolutionProposalPreview)
	}
	token := rand.Text()
	preview.expiresAt = now.Add(learning.EvolutionProposalTTL)
	p.previews[token] = preview
	return token, preview.expiresAt, nil
}

func (p *evolutionProposalState) preview(token string, consume bool) (evolutionProposalPreview, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	preview, ok := p.previews[token]
	if !ok || !time.Now().Before(preview.expiresAt) {
		delete(p.previews, token)
		return evolutionProposalPreview{}, false
	}
	if consume {
		delete(p.previews, token)
	}
	return preview, true
}

func writeEvolutionProposalError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errEvolutionProposalModel):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, learning.ErrEvolutionProposalPermit), errors.Is(err, learning.ErrEvolutionProposalBusy):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, learning.ErrEvolutionProposalOutput):
		writeErr(w, http.StatusBadGateway, err.Error())
	default:
		writeEvolutionError(w, err)
	}
}
