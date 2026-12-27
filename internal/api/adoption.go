package api

import (
	"errors"
	"net/http"

	"github.com/Cnkore007/Linyan/internal/memory"
)

func (s *Server) handleAdoptArtifact(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if !s.allowTaskAccess(w, r, taskID) {
		return
	}
	var body struct {
		TaskRevision    int `json:"task_revision"`
		ExpectedVersion int `json:"expected_version"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.TaskRevision <= 0 || body.ExpectedVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "请选择要采纳的制品版本")
		return
	}
	pin, err := s.mem.AdoptArtifact(r.Context(), taskID, r.PathValue("artifact_id"), body.TaskRevision, body.ExpectedVersion)
	switch {
	case errors.Is(err, memory.ErrAdoptionNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, memory.ErrAdoptionConflict):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		s.broadcast("update", `{"kind":"artifact_adopted"}`)
		writeJSON(w, http.StatusOK, pin)
	}
}
