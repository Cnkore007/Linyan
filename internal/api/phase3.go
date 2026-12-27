package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/sect"
)

func (s *Server) handlePolicyHistory(w http.ResponseWriter, r *http.Request) {
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope == "" {
		scope = "project:qinghe"
	}
	if err := policy.EnsureHistorySchema(r.Context(), s.store.DB()); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	entries, err := policy.ListPolicyHistory(r.Context(), s.store.DB(), scope)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []policy.PolicyHistoryEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handlePolicyRollback(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scope         string `json:"scope"`
		TargetVersion int    `json:"target_version"`
		Reason        string `json:"reason"`
		Actor         string `json:"actor"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	scope := strings.TrimSpace(body.Scope)
	if scope == "" {
		writeErr(w, http.StatusBadRequest, "scope 不能为空")
		return
	}
	if body.TargetVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "target_version 必须为正整数")
		return
	}
	actor := strings.TrimSpace(body.Actor)
	if actor == "" {
		actor = "user"
	}
	if err := policy.EnsureHistorySchema(r.Context(), s.store.DB()); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	entry, err := policy.RollbackPolicy(r.Context(), s.store.DB(), scope, body.TargetVersion, actor, strings.TrimSpace(body.Reason))
	if err != nil {
		if errors.Is(err, policy.ErrEmptyScope) || errors.Is(err, policy.ErrPolicyVersionNotFound) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.UpsertPolicy(r.Context(), entry.Policy); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"policy_rolled_back"}`)
	writeJSON(w, http.StatusOK, map[string]any{
		"policy": entry.Policy,
		"entry":  entry,
	})
}

func (s *Server) handleSectExpiring(w http.ResponseWriter, r *http.Request) {
	withinHours := 168
	if raw := strings.TrimSpace(r.URL.Query().Get("within_hours")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			writeErr(w, http.StatusBadRequest, "within_hours 必须为正整数")
			return
		}
		withinHours = v
	}
	ents, err := s.sect.ListEntitlements(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	reminders := sect.FindExpiringQuotas(ents, time.Now().UTC(), time.Duration(withinHours)*time.Hour)
	if reminders == nil {
		reminders = []sect.ExpiringQuotaReminder{}
	}
	writeJSON(w, http.StatusOK, reminders)
}

func (s *Server) handleGovernorNative(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, governor.CollectNativeSignals())
}

func (s *Server) handleDeviceBaseline(w http.ResponseWriter, r *http.Request) {
	prof := device.ProfileLocalDevice(s.dataDir)
	benches, err := s.store.ListDeviceBenchmarks(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	matrix := device.BuildBaselineMatrix(prof, benches)
	writeJSON(w, http.StatusOK, matrix)
}

func (s *Server) handleProbeLocalLLM(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Runtime  string `json:"runtime"`
		Endpoint string `json:"endpoint"`
		Model    string `json:"model"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rt := strings.TrimSpace(body.Runtime)
	ep := strings.TrimSpace(body.Endpoint)
	if rt == "" || ep == "" {
		writeErr(w, http.StatusBadRequest, "runtime 和 endpoint 不能为空")
		return
	}
	probe := device.ProbeLocalRuntime(r.Context(), device.LocalRuntimeConfig{
		Runtime:  rt,
		Endpoint: ep,
		Model:    strings.TrimSpace(body.Model),
	})
	writeJSON(w, http.StatusOK, probe)
}
