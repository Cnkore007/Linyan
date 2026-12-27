package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
)

func TestDeviceSetupRoute(t *testing.T) {
	srv, ts, _ := newTestServer(t)
	models, err := modelsettings.Open(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Set a dedicated loopback endpoint so this test never contacts installed runtimes.
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/api/tags" {
			t.Errorf("unexpected probe %v %v", r.Method, r.URL)
		}
		io.WriteString(w, `{"models":[{"name":"qwen3:latest"}]}`)
	}))
	defer endpoint.Close()
	if err := models.ActivateLocal(modelsettings.Local{Runtime: "ollama", Endpoint: device.StarterEndpoint}, modelsettings.Local{Runtime: "ollama", Endpoint: endpoint.URL, Model: "qwen3"}); err != nil {
		t.Fatal(err)
	}
	srv.SetModelSettings(models)
	ctx := t.Context()
	skills, err := srv.skills.ListSummaries(ctx, "")
	if err != nil || len(skills) == 0 {
		t.Fatalf("skills: %v", err)
	}
	if err := srv.skills.SetEnabled(ctx, skills[0].ID, false); err != nil {
		t.Fatal(err)
	}
	enabled := 0
	for _, sk := range skills[1:] {
		if sk.Enabled {
			enabled++
		}
	}
	url := ts.URL + "/api/device/setup"
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Origin", "https://example.org")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("cross-origin: %d", res.StatusCode)
	}
	res, err = http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out deviceSetup
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if res.Header.Get("Cache-Control") != "no-store" || out.Agents == nil || !slices.Contains(out.Runtimes, "Ollama") || out.Skills != enabled || out.ModelState != "configured" || out.Candidate != nil || out.OllamaReady {
		t.Fatalf("unexpected setup %+v", out)
	}
}

func TestDeviceSetupDiscovery(t *testing.T) {
	for _, tc := range []struct {
		mode, body, want, model string
		installed, ready        bool
	}{
		{"offline", "", "absent", "", false, false},
		{"external", "", "external", "", true, false},
		{"offline", `{}`, "unreachable", "", true, false},
		{"offline", `{"models":[]}`, "missing", "", true, true},
		{"offline", `{"models":[{"name":"qwen:cloud"}]}`, "missing", "", true, true},
		{"offline", `{"models":[{"name":"qwen","remote_host":"remote"},{"name":"nomic-embed-text"},{"name":"/Users/me/private"},{"name":"qwen3:4b"}]}`, "available", "qwen3:4b", true, false},
		{"local", `{"models":[{"name":"other"}]}`, "missing", "", true, false},
	} {
		t.Run(tc.want, func(t *testing.T) {
			has := func(names ...string) bool { return tc.installed && names[0] == "ollama" }
			check := func(ctx context.Context, cfg device.LocalRuntimeConfig) device.LocalRuntimeProbe {
				if tc.body == "" || cfg.Runtime != "ollama" || cfg.Endpoint != "" {
					t.Fatalf("unexpected probe %+v", cfg)
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.body) }))
				defer srv.Close()
				cfg.Endpoint = srv.URL
				p := device.ProbeLocalRuntime(ctx, cfg)
				p.Endpoint = device.StarterEndpoint
				return p
			}
			out := inspectSetup(t.Context(), tc.mode, modelsettings.Local{Runtime: "ollama", Model: "chosen"}, has, check)
			if out.ModelState != tc.want || out.OllamaReady != tc.ready || (out.Candidate != nil) != (tc.model != "") || out.Candidate != nil && out.Candidate.Model != tc.model {
				t.Fatalf("unexpected result: %+v", out)
			}
		})
	}
}

func TestSetupExecutableLocations(t *testing.T) {
	home, path := t.TempDir(), t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"fixture-agent": path, "fixture-local": bin} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not an executable program"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	has := setupExecutables(home, path)
	if !has("fixture-agent") || !has("fixture-local") || has("fixture-absent") {
		t.Fatal("unexpected detection")
	}
}

func TestSetupPrefersInstalledMLXModelOverDownload(t *testing.T) {
	has := func(names ...string) bool { return names[0] == "ollama" || names[0] == "mlx_lm.server" }
	check := func(ctx context.Context, cfg device.LocalRuntimeConfig) device.LocalRuntimeProbe {
		if cfg.Endpoint != "" || cfg.Model != "" {
			t.Fatalf("unexpected settings: %+v", cfg)
		}
		if cfg.Runtime == device.RuntimeOllama {
			return device.LocalRuntimeProbe{Endpoint: device.StarterEndpoint, AvailableModels: []string{}, LocalityVerified: true, Status: device.RuntimeStatusUnavailable}
		}
		if cfg.Runtime != device.RuntimeMLX {
			t.Fatal(cfg.Runtime)
		}
		return device.LocalRuntimeProbe{Endpoint: "http://127.0.0.1:8080", AvailableModels: []string{"mlx-community/Qwen3-4B-4bit"}, LocalityVerified: true, Status: device.RuntimeStatusAvailable}
	}
	out := inspectSetup(t.Context(), modelsettings.ModeOffline, modelsettings.Local{}, has, check)
	if !slices.Equal(out.Runtimes, []string{"Ollama", "MLX"}) || out.OllamaReady || out.ModelState != "available" || out.Candidate == nil || out.Candidate.Runtime != device.RuntimeMLX {
		t.Fatalf("unexpected setup: %+v", out)
	}
}
