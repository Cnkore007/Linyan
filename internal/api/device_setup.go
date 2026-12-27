package api

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
)

type deviceSetup struct {
	NetworkAvailable bool                 `json:"network_available"`
	Agents           []string             `json:"agents"`
	Runtimes         []string             `json:"runtimes"`
	Skills           int                  `json:"skills"`
	ModelState       string               `json:"model_state"`
	Candidate        *modelsettings.Local `json:"candidate,omitempty"`
	OllamaReady      bool                 `json:"ollama_ready"`
}

// Check fixed executable names only. Never execute tools or inspect their settings.
func setupExecutables(home, path string) func(...string) bool {
	dirs := filepath.SplitList(path)
	if home != "" {
		for _, dir := range []string{".local/bin", "bin", ".npm-global/bin", ".bun/bin", ".cargo/bin", ".antigravity/antigravity/bin"} {
			dirs = append(dirs, filepath.Join(home, dir))
		}
	}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	}
	return func(names ...string) bool {
		for _, name := range names {
			roots := dirs
			if strings.Contains(name, ".app/") {
				if runtime.GOOS != "darwin" {
					continue
				}
				roots = []string{"/Applications", filepath.Join(home, "Applications")}
			}
			for _, dir := range roots {
				if !filepath.IsAbs(dir) {
					continue
				}
				file := filepath.Join(dir, name)
				if runtime.GOOS == "windows" {
					file += ".exe"
				}
				if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0111 != 0) {
					return true
				}
			}
		}
		return false
	}
}

func detectSetup(ctx context.Context, settings *modelsettings.Service) deviceSetup {
	home, _ := os.UserHomeDir()
	mode, local := settings.LocalSnapshot()
	return inspectSetup(ctx, mode, local, setupExecutables(home, os.Getenv("PATH")), device.ProbeLocalRuntime)
}

func inspectSetup(ctx context.Context, mode string, local modelsettings.Local, installed func(...string) bool, probe func(context.Context, device.LocalRuntimeConfig) device.LocalRuntimeProbe) deviceSetup {
	out := inspectDependencies(ctx, mode, local, installed, probe)
	out.Agents = installedAgents(installed)
	return out
}

func installedAgents(installed func(...string) bool) []string {
	agents := []string{}
	for _, tool := range []struct {
		name     string
		commands []string
	}{
		{"Codex", []string{"codex", "Codex.app/Contents/Resources/codex"}},
		{"agy", []string{"agy", "Antigravity.app/Contents/Resources/app/bin/agy"}},
		{"Claude Code", []string{"claude", "Claude.app/Contents/Resources/claude"}},
		{"Gemini", []string{"gemini"}},
	} {
		if installed(tool.commands...) {
			agents = append(agents, tool.name)
		}
	}
	return agents
}

func inspectDependencies(ctx context.Context, mode string, local modelsettings.Local, installed func(...string) bool, probe func(context.Context, device.LocalRuntimeConfig) device.LocalRuntimeProbe) deviceSetup {
	out := deviceSetup{Agents: []string{}, Runtimes: []string{}, ModelState: "absent"}
	if mode == modelsettings.ModeExternal {
		out.ModelState = "external"
	}
	for _, rt := range []struct {
		id, label string
		installed bool
	}{
		{device.RuntimeOllama, "Ollama", installed("ollama", "Ollama.app/Contents/Resources/ollama")},
		{device.RuntimeMLX, "MLX", installed("mlx_lm.server", "mlx_lm.generate", "mlx_lm")},
	} {
		active := mode == modelsettings.ModeLocal && local.Runtime == rt.id
		if !rt.installed && !active {
			continue
		}
		if rt.installed {
			out.Runtimes = append(out.Runtimes, rt.label)
		}
		if mode == modelsettings.ModeExternal || mode == modelsettings.ModeLocal && !active || out.Candidate != nil {
			continue
		}
		cfg := device.LocalRuntimeConfig{Runtime: rt.id, Timeout: 1200 * time.Millisecond}
		if active {
			cfg.Endpoint = local.Endpoint
			cfg.Model = local.Model
		}
		p := probe(ctx, cfg)
		if p.AvailableModels == nil {
			if out.ModelState == "absent" {
				out.ModelState = "unreachable"
			}
			continue
		}
		if !rt.installed {
			out.Runtimes = append(out.Runtimes, rt.label)
		}
		out.ModelState = "missing"
		if mode == modelsettings.ModeOffline && rt.id == device.RuntimeOllama && p.Endpoint == device.StarterEndpoint {
			out.OllamaReady = true
		}
		if !p.LocalityVerified || p.Status != device.RuntimeStatusAvailable {
			continue
		}
		if active {
			if generationModel(p.Model) {
				out.ModelState = "configured"
			}
			continue
		}
		for _, model := range p.AvailableModels {
			if !generationModel(model) {
				continue
			}
			out.Candidate = &modelsettings.Local{Runtime: rt.id, Endpoint: p.Endpoint, Model: model}
			out.ModelState = "available"
			out.OllamaReady = false
			break
		}
	}
	return out
}

// Listing APIs do not guarantee chat support. Exclude non-generation families,
// path-like IDs and remote aliases without sending a test prompt.
var setupModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*(/[a-zA-Z0-9][a-zA-Z0-9_.-]*)?(:[a-zA-Z0-9][a-zA-Z0-9_.-]*)?$`)

func generationModel(name string) bool {
	if len(name) > 160 || !setupModelID.MatchString(name) {
		return false
	}
	id := strings.ToLower(name)
	for _, marker := range []string{"cloud", "remote", "proxy", "embed", "rerank", "bert", "bge-", "nomic-", "whisper", "clip-", "stable-diffusion", ".."} {
		if strings.Contains(id, marker) {
			return false
		}
	}
	return true
}
