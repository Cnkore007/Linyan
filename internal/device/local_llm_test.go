package device

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeAndBenchOllamaLoopback(t *testing.T) {
	var sawPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "qwen3:cloud"},
					{"name": "qwen2.5:7b"},
				},
			})
		case "/api/generate":
			var req struct {
				Model  string `json:"model"`
				Prompt string `json:"prompt"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if strings.Contains(req.Model, ":cloud") {
				t.Errorf("cloud model should never receive prompt: %s", req.Model)
			}
			sawPrompt = req.Prompt
			_ = json.NewEncoder(w).Encode(map[string]any{
				"response": "这是一次本地合成短测试响应。",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := LocalRuntimeConfig{
		Runtime:  RuntimeOllama,
		Endpoint: srv.URL,
		Timeout:  2 * time.Second,
	}

	probe := ProbeLocalRuntime(context.Background(), cfg)
	if probe.Status != RuntimeStatusAvailable || !probe.LocalityVerified {
		t.Fatalf("expected available local ollama probe, got %+v", probe)
	}
	if probe.Model != "qwen2.5:7b" {
		t.Fatalf("expected cloud model skipped and local model selected, got %q", probe.Model)
	}

	res := RunLocalLLMShortBench(context.Background(), cfg)
	if res.Status != RuntimeStatusAvailable || !res.LocalityVerified {
		t.Fatalf("expected bench available + locality verified, got %+v", res)
	}
	if sawPrompt != syntheticBenchPrompt {
		t.Fatalf("expected synthetic prompt only, got %q", sawPrompt)
	}
	if res.ResponsePreview == "" {
		t.Fatalf("expected non-empty response preview")
	}
}

func TestProbeAndBenchOpenAICompatibleRuntimes(t *testing.T) {
	for _, rtName := range []string{RuntimeLlamaCpp, RuntimeMLX} {
		t.Run(rtName, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/models":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"data": []map[string]any{{"id": "local-small-model"}},
					})
				case "/v1/chat/completions":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"choices": []map[string]any{
							{"message": map[string]any{"content": "ok"}},
						},
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			res := RunLocalLLMShortBench(context.Background(), LocalRuntimeConfig{
				Runtime:  rtName,
				Endpoint: srv.URL,
				Timeout:  2 * time.Second,
			})
			if res.Status != RuntimeStatusAvailable || !res.LocalityVerified || res.Model != "local-small-model" {
				t.Fatalf("unexpected bench result for %s: %+v", rtName, res)
			}
		})
	}
}

func TestLocalLLMRejectsNonLocalAndCloudModels(t *testing.T) {
	nonLocalURLs := []string{
		"https://api.example.com",
		"http://192.168.1.50:11434",
		"http://localhost.evil.com:11434",
		"http://127.0.0.1.nip.io:11434",
		"http://0.0.0.0:11434",
		"http://user:pass@127.0.0.1:11434",
		"ftp://127.0.0.1:11434",
	}
	for _, rawURL := range nonLocalURLs {
		probe := ProbeLocalRuntime(context.Background(), LocalRuntimeConfig{
			Runtime:  RuntimeOllama,
			Endpoint: rawURL,
		})
		if probe.Status != RuntimeStatusRejectedNonLocal || probe.LocalityVerified {
			t.Fatalf("expected non-local rejection for %q, got %+v", rawURL, probe)
		}
		bench := RunLocalLLMShortBench(context.Background(), LocalRuntimeConfig{
			Runtime:  RuntimeOllama,
			Endpoint: rawURL,
			Model:    "local-model",
		})
		if bench.Status != RuntimeStatusRejectedNonLocal || bench.LocalityVerified {
			t.Fatalf("expected non-local bench rejection for %q, got %+v", rawURL, bench)
		}
	}

	var generateCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "deepseek-v3:cloud"},
				},
			})
		case "/api/generate":
			generateCalls.Add(1)
			http.Error(w, "should never be called", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	// Explicit :cloud model rejected before network call.
	res := RunLocalLLMShortBench(context.Background(), LocalRuntimeConfig{
		Runtime:  RuntimeOllama,
		Endpoint: srv.URL,
		Model:    "qwen3:cloud",
	})
	if res.Status != RuntimeStatusRejectedNonLocal || res.LocalityVerified {
		t.Fatalf("expected explicit :cloud rejection, got %+v", res)
	}

	// Discovered-only :cloud model rejected before inference POST.
	resAuto := RunLocalLLMShortBench(context.Background(), LocalRuntimeConfig{
		Runtime:  RuntimeOllama,
		Endpoint: srv.URL,
	})
	if resAuto.Status != RuntimeStatusRejectedNonLocal || resAuto.LocalityVerified {
		t.Fatalf("expected auto-discovered :cloud rejection, got %+v", resAuto)
	}
	if generateCalls.Load() != 0 {
		t.Fatalf("expected 0 inference calls for cloud models, got %d", generateCalls.Load())
	}
}

func TestLocalLLMBlocksRedirectsAndHandlesFailures(t *testing.T) {
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://api.example.com/v1/models", http.StatusFound)
	}))
	defer redirectSrv.Close()

	probe := ProbeLocalRuntime(context.Background(), LocalRuntimeConfig{
		Runtime:  RuntimeLlamaCpp,
		Endpoint: redirectSrv.URL,
	})
	if probe.Status != RuntimeStatusRejectedNonLocal || probe.LocalityVerified {
		t.Fatalf("expected redirect rejected as non-local, got %+v", probe)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer failSrv.Close()

	failProbe := ProbeLocalRuntime(context.Background(), LocalRuntimeConfig{
		Runtime:  RuntimeOllama,
		Endpoint: failSrv.URL,
	})
	if failProbe.Status != RuntimeStatusFailed || failProbe.LocalityVerified {
		t.Fatalf("expected HTTP 500 to yield failed status, got %+v", failProbe)
	}

	// Closed local port -> unavailable.
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	unavail := ProbeLocalRuntime(context.Background(), LocalRuntimeConfig{
		Runtime:  RuntimeOllama,
		Endpoint: closedURL,
		Timeout:  500 * time.Millisecond,
	})
	if unavail.Status != RuntimeStatusUnavailable || unavail.LocalityVerified {
		t.Fatalf("expected closed port to yield unavailable, got %+v", unavail)
	}

	// Cancelled context -> failed, not available.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := RunLocalLLMShortBench(cctx, LocalRuntimeConfig{
		Runtime:  RuntimeOllama,
		Endpoint: failSrv.URL,
		Model:    "local-model",
	})
	if cancelled.Status != RuntimeStatusFailed || cancelled.LocalityVerified {
		t.Fatalf("expected cancelled context failure, got %+v", cancelled)
	}
}
