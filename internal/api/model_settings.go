package api

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
)

// SetModelSettings registers host-local settings routes before serving requests.
func (s *Server) SetModelSettings(settings *modelsettings.Service) {
	s.evolutionProposals.settings = settings
	s.registerSetupActions(settings)
	s.registerModelComparison(settings)
	s.registerExternalPreview(settings)
	s.mux.HandleFunc("POST /api/device/connectivity", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		var input struct{}
		if !readModelSettingsJSON(w, r, &input) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, device.CheckConnectivity(r.Context()))
	})
	s.mux.HandleFunc("GET /api/device/setup", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		home, _ := os.UserHomeDir()
		installed := setupExecutables(home, os.Getenv("PATH"))
		phase := r.URL.Query().Get("phase")
		if phase == "agents" {
			writeJSON(w, http.StatusOK, installedAgents(installed))
			return
		}
		skills, err := s.skills.ListSummaries(r.Context(), "")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "无法读取技能列表")
			return
		}
		mode, local := settings.LocalSnapshot()
		setup := inspectDependencies(r.Context(), mode, local, installed, device.ProbeLocalRuntime)
		if phase != "dependencies" {
			setup.Agents = installedAgents(installed)
		}
		setup.NetworkAvailable = device.NetworkAvailable()
		for _, skill := range skills {
			if skill.Enabled {
				setup.Skills++
			}
		}
		writeJSON(w, http.StatusOK, setup)
	})
	s.mux.HandleFunc("GET /api/settings/models", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, settings.Get())
	})
	s.mux.HandleFunc("PUT /api/settings/models", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var in modelsettings.Update
		if !readModelSettingsJSON(w, r, &in) {
			return
		}
		view, err := settings.Save(in)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, view)
		case errors.Is(err, modelsettings.ErrInvalidSettings):
			writeErr(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, keychain.ErrUnavailable):
			writeErr(w, http.StatusServiceUnavailable, err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, "无法保存模型设置")
		}
	})
	s.mux.HandleFunc("POST /api/settings/models/probe", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var in modelsettings.Local
		if !readModelSettingsJSON(w, r, &in) {
			return
		}
		if in.Runtime != device.RuntimeOllama && in.Runtime != device.RuntimeMLX {
			writeErr(w, http.StatusBadRequest, "请选择 Ollama 或 MLX")
			return
		}
		probe := device.ProbeLocalRuntime(r.Context(), in.RuntimeConfig())
		writeJSON(w, http.StatusOK, probe)
	})
}

func readModelSettingsJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "模型设置请求需要 application/json")
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	if err := decoder.Decode(value); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeErr(w, http.StatusBadRequest, "模型设置请求无效")
		return false
	}
	return true
}
