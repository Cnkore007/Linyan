package api

import (
	"errors"
	"net/http"

	"github.com/Cnkore007/Linyan/internal/modelsettings"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
)

type draftEditRequest struct {
	TaskRevision int               `json:"task_revision"`
	Edits        []store.DraftEdit `json:"edits"`
	PreviewToken string            `json:"preview_token"`
}

func (s *Server) registerRecoveryRoutes() {
	s.mux.HandleFunc("POST /api/tasks/{id}/draft-edits/preview", s.handlePreviewDraftEdits)
	s.mux.HandleFunc("POST /api/tasks/{id}/draft-edits/apply", s.handleApplyDraftEdits)
	s.mux.HandleFunc("POST /api/tasks/{id}/draft-edits/undo", s.handleUndoDraftEdit)
	s.mux.HandleFunc("GET /api/tasks/{id}/draft-edits/{artifact_id}/history", s.handleDraftHistory)
	s.mux.HandleFunc("POST /api/tasks/{id}/actions/{action_id}/reconcile", s.handleExternalReconciliation)
	s.mux.HandleFunc("DELETE /api/tasks/{id}/external-preview/{approval_token}", s.handleWithdrawExternalApproval)
}

func (s *Server) handlePreviewDraftEdits(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if !s.allowTaskAccess(w, r, taskID) {
		return
	}
	var input draftEditRequest
	if !readRecoveryJSON(w, r, &input) {
		return
	}
	preview, err := s.store.PreviewDraftEdits(r.Context(), taskID, input.TaskRevision, input.Edits)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleApplyDraftEdits(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if !s.allowTaskAccess(w, r, taskID) {
		return
	}
	var input draftEditRequest
	if !readRecoveryJSON(w, r, &input) {
		return
	}
	artifacts, err := s.store.ApplyDraftEdits(r.Context(), taskID, input.TaskRevision, input.Edits, input.PreviewToken, scheduler.ReviewEditedWeeklyDraft)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	s.broadcast("update", `{"kind":"draft_edited"}`)
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": artifacts})
}

func (s *Server) handleUndoDraftEdit(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if !s.allowTaskAccess(w, r, taskID) {
		return
	}
	var input struct {
		TaskRevision    int    `json:"task_revision"`
		ArtifactID      string `json:"artifact_id"`
		ExpectedVersion int    `json:"expected_version"`
	}
	if !readRecoveryJSON(w, r, &input) {
		return
	}
	artifact, err := s.store.UndoDraftEdit(r.Context(), taskID, input.ArtifactID, input.TaskRevision, input.ExpectedVersion, scheduler.ReviewEditedWeeklyDraft)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	s.broadcast("update", `{"kind":"draft_edited"}`)
	writeJSON(w, http.StatusOK, map[string]any{"artifact": artifact})
}

func (s *Server) handleDraftHistory(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if !s.allowTaskAccess(w, r, taskID) {
		return
	}
	history, err := s.store.GetDraftHistory(r.Context(), taskID, r.PathValue("artifact_id"))
	if err != nil {
		writeDraftError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, history)
}

func (s *Server) registerExternalPreview(settings *modelsettings.Service) {
	s.mux.HandleFunc("POST /api/tasks/{id}/external-preview", func(w http.ResponseWriter, r *http.Request) {
		taskID := r.PathValue("id")
		if !requireHostLocalRequest(w, r) || !s.allowTaskAccess(w, r, taskID) {
			return
		}
		var input struct {
			BudgetCapCents int64 `json:"budget_cap_cents"`
		}
		if !readModelSettingsJSON(w, r, &input) {
			return
		}
		view := settings.Get()
		if view.Mode != modelsettings.ModeExternal || !view.External.KeyConfigured {
			writeErr(w, http.StatusConflict, "外部模型尚未配置")
			return
		}
		preview, err := s.sched.PreviewExternalApproval(r.Context(), taskID, view.External.SettingsRevision, input.BudgetCapCents)
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if view.External.CostPerCallCents > preview.BudgetCapCents {
			writeErr(w, http.StatusConflict, "配置的单次费用估算超过本次上限")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, struct {
			scheduler.ExternalApprovalPreview
			Endpoint           string `json:"endpoint"`
			Model              string `json:"model"`
			EstimatedCostCents int64  `json:"estimated_cost_cents"`
		}{preview, view.External.Endpoint, view.External.Model, view.External.CostPerCallCents})
	})
}

func (s *Server) handleWithdrawExternalApproval(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if !requireHostLocalRequest(w, r) || !s.allowTaskAccess(w, r, taskID) {
		return
	}
	if err := s.sched.WithdrawExternalApproval(r.Context(), taskID, r.PathValue("approval_token")); err != nil {
		writeErr(w, http.StatusInternalServerError, "无法撤销外部模型授权")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleExternalReconciliation(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if !requireHostLocalRequest(w, r) || !s.allowTaskAccess(w, r, taskID) {
		return
	}
	var input struct {
		Outcome string `json:"outcome"`
		Receipt string `json:"receipt"`
	}
	if !readModelSettingsJSON(w, r, &input) {
		return
	}
	action, err := s.sched.ReconcileExternalAction(r.Context(), taskID, r.PathValue("action_id"), input.Outcome, input.Receipt)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"external_action_reconciled"}`)
	writeJSON(w, http.StatusOK, map[string]any{"action": action})
}

func readRecoveryJSON(w http.ResponseWriter, r *http.Request, dest any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := readJSON(r, dest); err != nil {
		writeErr(w, http.StatusBadRequest, "稿件编辑请求无效")
		return false
	}
	return true
}

func writeDraftError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrDraftNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrDraftInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrDraftConflict), errors.Is(err, store.ErrDraftPreview), errors.Is(err, store.ErrDraftAccepted), errors.Is(err, store.ErrDraftNoUndo):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "无法保存或读取稿件版本")
	}
}
