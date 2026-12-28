package api

import (
	"errors"
	"net/http"

	"github.com/Cnkore007/Linyan/internal/modelsettings"
)

func (s *Server) registerModelComparison(settings *modelsettings.Service) {
	s.mux.HandleFunc("GET /api/settings/models/comparison-samples", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		samples, err := modelsettings.ListComparisonSamples(r.Context(), s.store)
		if err != nil {
			writeModelComparisonError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"samples": samples})
	})
	s.mux.HandleFunc("POST /api/settings/models/compare", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var input struct {
			Candidate modelsettings.Local       `json:"candidate"`
			Samples   []modelsettings.SampleRef `json:"samples"`
		}
		if !readModelSettingsJSON(w, r, &input) {
			return
		}
		result, err := settings.Compare(r.Context(), s.store, input.Candidate, input.Samples)
		if err != nil {
			writeModelComparisonError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	s.mux.HandleFunc("POST /api/settings/models/activate", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var input struct {
			ID        string `json:"comparison_id"`
			Confirmed bool   `json:"confirmed"`
		}
		if !readModelSettingsJSON(w, r, &input) {
			return
		}
		view, err := settings.ActivateComparedModel(r.Context(), s.store, input.ID, input.Confirmed)
		if err != nil {
			writeModelComparisonError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	s.mux.HandleFunc("POST /api/settings/models/rollback", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var input struct {
			SwitchID string `json:"switch_id"`
		}
		if !readModelSettingsJSON(w, r, &input) {
			return
		}
		view, err := settings.RollbackComparedModel(input.SwitchID)
		if err != nil {
			writeModelComparisonError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
}

func writeModelComparisonError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, modelsettings.ErrComparisonInput):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, modelsettings.ErrComparisonStale), errors.Is(err, modelsettings.ErrComparisonBusy), errors.Is(err, modelsettings.ErrComparisonGate):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "无法完成本地模型对照操作")
	}
}
