package api

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
)

// This is a user-requested foreground check, capped at 32 tokens. Background
// workloads continue to use normal idle admission. Respect media, power,
// temperature, explicit pause and reserved memory even in the foreground.
func allowSetupCheck(st governor.Status) bool {
	return st.OnACPower && st.LightAllowed && st.BurstDownloadAllowed && st.AvailableNewMiB >= 2048 &&
		(st.HeavyAllowed || st.EffectiveActivity == governor.ActivityActiveWork)
}

func (s *Server) registerSetupActions(settings *modelsettings.Service) {
	var busy sync.Mutex
	s.mux.HandleFunc("POST /api/device/setup", func(w http.ResponseWriter, r *http.Request) {
		if !requireHostLocalRequest(w, r) {
			return
		}
		var in struct {
			Local         modelsettings.Local `json:"local"`
			Download      bool                `json:"download"`
			TestAndEnable bool                `json:"test_and_enable"`
		}
		if !readModelSettingsJSON(w, r, &in) {
			return
		}
		if !in.TestAndEnable || in.Local.Model == "" {
			writeErr(w, 400, "需要确认本机试运行和启用")
			return
		}
		if !busy.TryLock() {
			writeErr(w, 409, "已有本机配置正在进行")
			return
		}
		defer busy.Unlock()
		mode, previous := settings.LocalSnapshot()
		if mode != modelsettings.ModeOffline {
			writeErr(w, 409, "保留当前模型设置")
			return
		}
		ctx := r.Context()
		info := detectSetup(ctx, settings)
		if !allowSetupCheck(s.gov.Status()) {
			writeErr(w, 409, "请接通电源，并在本机资源充足时重试")
			return
		}
		if in.Download {
			starter := modelsettings.Local{Runtime: device.RuntimeOllama, Endpoint: device.StarterEndpoint, Model: device.StarterModel}
			if !info.OllamaReady || in.Local != starter || device.ProfileLocalDevice(s.dataDir).FreeDiskGiB < 4 {
				writeErr(w, 409, "请重新检查 Ollama 和可用空间")
				return
			}
			if device.PullStarter(ctx) != nil {
				writeErr(w, 502, "下载未完成，已保留原设置")
				return
			}
		} else if info.Candidate == nil || *info.Candidate != in.Local {
			writeErr(w, 409, "可用模型已变化，请重新检测")
			return
		}
		cfg := in.Local.RuntimeConfig()
		cfg.Timeout = 60 * time.Second
		if p := device.ProbeLocalRuntime(ctx, cfg); p.Status != device.RuntimeStatusAvailable || !p.LocalityVerified || !allowSetupCheck(s.gov.Status()) {
			writeErr(w, 409, "暂时无法验证本机模型")
			return
		}
		result := device.RunLocalLLMShortBench(ctx, cfg)
		if result.Status != device.RuntimeStatusAvailable || !result.LocalityVerified || strings.TrimSpace(result.ResponsePreview) == "" {
			writeErr(w, 502, "试运行未通过，已保留原设置")
			return
		}
		if ctx.Err() != nil || settings.ActivateLocal(previous, in.Local) != nil {
			writeErr(w, 409, "未切换模型，请重新检测")
			return
		}
		writeJSON(w, 200, map[string]bool{"enabled": true})
	})
}
