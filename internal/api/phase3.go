package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/mcp"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/store"
)

func (s *Server) handleUpsertPolicy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Policy core.Policy `json:"policy"`
		Actor  string      `json:"actor"`
		Reason string      `json:"reason"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Policy.Scope = strings.TrimSpace(body.Policy.Scope)
	if body.Policy.Scope == "" {
		writeErr(w, http.StatusBadRequest, "policy.scope 不能为空")
		return
	}
	actor := strings.TrimSpace(body.Actor)
	if actor == "" {
		actor = "user"
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		reason = "更新策略"
	}
	if err := policy.EnsureHistorySchema(r.Context(), s.store.DB()); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	entry, err := policy.RecordPolicyVersion(r.Context(), s.store.DB(), body.Policy, actor, reason)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpsertPolicy(r.Context(), entry.Policy); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"policy_updated"}`)
	writeJSON(w, http.StatusCreated, map[string]any{
		"policy": entry.Policy,
		"entry":  entry,
	})
}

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
	fluencyRuns, err := s.store.ListDeviceFluencyRuns(r.Context(), "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	matrix := device.BuildBaselineMatrixWithFluency(prof, benches, fluencyRuns)
	writeJSON(w, http.StatusOK, matrix)
}

func (s *Server) handleListDeviceFluency(w http.ResponseWriter, r *http.Request) {
	tier := strings.TrimSpace(r.URL.Query().Get("tier"))
	runs, err := s.store.ListDeviceFluencyRuns(r.Context(), tier)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if runs == nil {
		runs = []store.DeviceFluencyRun{}
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) handleRecordDeviceFluency(w http.ResponseWriter, r *http.Request) {
	var run store.DeviceFluencyRun
	if err := readJSON(r, &run); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	switch run.Tier {
	case "8GB", "16GB", "24GB+":
	default:
		writeErr(w, http.StatusBadRequest, "tier 必须为 8GB、16GB 或 24GB+")
		return
	}
	switch run.Mode {
	case "no_background", "unthrottled_load", "governor_yielding":
	default:
		writeErr(w, http.StatusBadRequest, "mode 必须为 no_background、unthrottled_load 或 governor_yielding")
		return
	}
	if err := s.store.UpsertDeviceFluencyRun(r.Context(), run); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	prof := device.ProfileLocalDevice(s.dataDir)
	benches, _ := s.store.ListDeviceBenchmarks(r.Context())
	runs, _ := s.store.ListDeviceFluencyRuns(r.Context(), "")
	matrix := device.BuildBaselineMatrixWithFluency(prof, benches, runs)
	s.broadcast("update", `{"kind":"fluency_recorded"}`)
	writeJSON(w, http.StatusCreated, map[string]any{
		"run":    run,
		"matrix": matrix,
	})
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

func (s *Server) handleSectSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ExplicitlyAuthorized bool              `json:"explicitly_authorized"`
		SourceURL            string            `json:"source_url"`
		SourceName           string            `json:"source_name"`
		BearerToken          string            `json:"bearer_token"`
		Headers              map[string]string `json:"headers"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	conn := &sect.HTTPReadOnlyConnector{}
	res, err := conn.FetchEntitlements(r.Context(), sect.ConnectorAuth{
		ExplicitlyAuthorized: body.ExplicitlyAuthorized,
		SourceURL:            strings.TrimSpace(body.SourceURL),
		SourceName:           strings.TrimSpace(body.SourceName),
		BearerToken:          body.BearerToken,
		Headers:              body.Headers,
	})
	if err != nil {
		switch {
		case errors.Is(err, sect.ErrNotAuthorized):
			writeErr(w, http.StatusForbidden, err.Error())
		case errors.Is(err, sect.ErrMissingSourceURL), errors.Is(err, sect.ErrInvalidSourceURL), errors.Is(err, sect.ErrInsecureEndpoint):
			writeErr(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, sect.ErrConnectorAuth):
			writeErr(w, http.StatusUnauthorized, err.Error())
		default:
			writeErr(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	for _, ent := range res.Entitlements {
		if err := s.sect.UpsertEntitlement(r.Context(), ent); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	s.broadcast("update", `{"kind":"sect_synced"}`)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMCPSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ServerID      string            `json:"server_id"`
		Name          string            `json:"name"`
		Endpoint      string            `json:"endpoint"`
		Trusted       bool              `json:"trusted"`
		AllowedScopes []string          `json:"allowed_scopes"`
		Headers       map[string]string `json:"headers"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	body.ServerID = strings.TrimSpace(body.ServerID)
	body.Endpoint = strings.TrimSpace(body.Endpoint)
	if body.ServerID == "" || body.Endpoint == "" {
		writeErr(w, http.StatusBadRequest, "server_id 和 endpoint 不能为空")
		return
	}
	if !body.Trusted {
		writeErr(w, http.StatusForbidden, "mcp: 未受信任来源禁止同步工具目录")
		return
	}
	transport := mcp.TransportHTTP
	if strings.HasPrefix(strings.ToLower(body.Endpoint), "https://") {
		transport = mcp.TransportHTTPS
	} else if !strings.HasPrefix(strings.ToLower(body.Endpoint), "http://") {
		writeErr(w, http.StatusBadRequest, "mcp: 仅允许通过 API 同步 http/https Streamable HTTP 端点（禁止远程启动 stdio 子进程）")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = body.ServerID
	}
	if err := s.mcpCat.RegisterServer(mcp.ServerConfig{
		ID:            body.ServerID,
		Name:          name,
		Version:       "1.0.0",
		Transport:     transport,
		Endpoint:      body.Endpoint,
		Trusted:       true,
		AllowedScopes: body.AllowedScopes,
		AutoStart:     false,
	}); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cli, err := mcp.NewClient(mcp.ClientConfig{
		Transport: transport,
		Endpoint:  body.Endpoint,
		Headers:   body.Headers,
		AutoStart: false,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defer func() { _ = cli.Close() }()

	tools, err := cli.SyncCatalog(r.Context(), s.mcpCat, body.ServerID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"mcp_synced"}`)
	writeJSON(w, http.StatusOK, map[string]any{
		"server_id": body.ServerID,
		"count":     len(tools),
		"tools":     tools,
	})
}
