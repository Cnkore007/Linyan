package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
)

func (s *Server) registerEvolutionRoutes() {
	s.registerEvolutionProposalRoutes()
	s.mux.HandleFunc("GET /api/evolution", s.handleEvolution)
	s.mux.HandleFunc("POST /api/evolution/replay", s.handleEvolutionReplay)
	s.mux.HandleFunc("POST /api/evolution/replays/{id}/trial", s.handleEvolutionTrial)
	s.mux.HandleFunc("POST /api/evolution/replays/{id}/rollback", s.handleEvolutionTrial)
}

func (s *Server) handleEvolution(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireHostLocalRequest(w, r) {
		return
	}
	project := r.URL.Query().Get("project_id")
	if project == "" {
		writeErr(w, http.StatusBadRequest, "请先选择项目")
		return
	}
	view, err := s.evalH.Evolution(r.Context(), project)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法读取本机复盘记录")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func readEvolutionJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeErr(w, http.StatusBadRequest, "复盘请求包含不支持的字段或格式")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "复盘请求必须只有一个对象")
		return false
	}
	return true
}

func (s *Server) handleEvolutionReplay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireHostLocalRequest(w, r) {
		return
	}
	var req eval.ReplayRequest
	if !readEvolutionJSON(w, r, &req) {
		return
	}
	if !req.Confirmed {
		writeEvolutionError(w, eval.ErrReplayConsent)
		return
	}
	reservation := store.NewID("rsi-admit")
	if s.gov == nil || !s.gov.TryAdmit(reservation, 32, governor.WorkHeavy).Admitted {
		writeErr(w, http.StatusConflict, "前台空闲后可重新开始本机复盘")
		return
	}
	defer s.gov.Release(reservation)
	report, err := s.evalH.ReplayWeeklyWithProposals(r.Context(), req, s.takeEvolutionProposals)
	if err != nil {
		writeEvolutionError(w, err)
		return
	}
	s.broadcast("update", `{"kind":"evolution_replayed"}`)
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleEvolutionTrial(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireHostLocalRequest(w, r) {
		return
	}
	var body struct {
		ProjectID string `json:"project_id"`
		Confirmed bool   `json:"confirmed"`
	}
	if !readEvolutionJSON(w, r, &body) {
		return
	}
	enable := strings.HasSuffix(r.URL.Path, "/trial")
	report, err := s.evalH.SetWeeklyTrial(r.Context(), body.ProjectID, r.PathValue("id"), enable, body.Confirmed)
	if err != nil {
		writeEvolutionError(w, err)
		return
	}
	s.broadcast("update", `{"kind":"evolution_trial_changed"}`)
	writeJSON(w, http.StatusOK, report)
}

func writeEvolutionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, eval.ErrReplayConsent):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, eval.ErrReplaySample), errors.Is(err, scheduler.ErrWeeklyReplaySource):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, eval.ErrReplayTransition), errors.Is(err, learning.ErrEvolutionProposalPermit):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "无法完成本机周报复盘")
	}
}
