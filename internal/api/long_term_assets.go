package api

import (
	"errors"
	"net/http"

	"github.com/Cnkore007/Linyan/internal/skills"
)

func (s *Server) registerLongTermAssetRoutes() {
	s.mux.HandleFunc("GET /api/memory/{id}/explain", s.handleMemoryExplanation)
	s.mux.HandleFunc("GET /api/skills/{id}/versions", s.handleSkillVersions)
	s.mux.HandleFunc("POST /api/skills/{id}/versions/activate", s.handleActivateSkillVersion)
}

func (s *Server) handleMemoryExplanation(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	result, err := s.mem.Explain(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if result == nil {
		writeErr(w, http.StatusNotFound, "记忆不存在")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleSkillVersions(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	result, err := s.skills.ListVersions(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(result.Versions) == 0 {
		writeErr(w, http.StatusNotFound, "技能不存在")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleActivateSkillVersion(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	var body struct {
		Digest    string `json:"digest"`
		Expected  string `json:"expected_current_digest"`
		Confirmed bool   `json:"confirmed"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := s.skills.ActivateVersion(r.Context(), r.PathValue("id"), body.Digest, body.Expected, body.Confirmed)
	switch {
	case errors.Is(err, skills.ErrVersionConflict):
		writeErr(w, http.StatusConflict, "当前技能版本已变更，请刷新后复核")
	case errors.Is(err, skills.ErrVersionMissing):
		writeErr(w, http.StatusNotFound, "技能版本在当前范围中不存在")
	case errors.Is(err, skills.ErrReviewRequired):
		writeErr(w, http.StatusBadRequest, "请确认已复核技能版本")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		s.broadcast("update", `{"kind":"skill_version_activated"}`)
		writeJSON(w, http.StatusOK, result)
	}
}
