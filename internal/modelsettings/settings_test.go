package modelsettings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

type fixtureKeychain map[string]string

func (f fixtureKeychain) Available() bool { return f != nil }
func (f fixtureKeychain) Get(account string) (string, error) {
	key, ok := f[account]
	if !ok {
		return "", keychain.ErrNotFound
	}
	return key, nil
}
func (f fixtureKeychain) Put(account, value string) error { f[account] = value; return nil }
func (f fixtureKeychain) Delete(account string) error     { delete(f, account); return nil }

func TestSettingsPersistWithoutAPIKey(t *testing.T) {
	dir := t.TempDir()
	keys := fixtureKeychain{}
	router := routing.NewRouter(nil, nil)
	svc, err := Open(dir, keys, router)
	if err != nil {
		t.Fatal(err)
	}
	if svc.Get().Mode != ModeOffline || router.AdapterByID(runtime.ConfiguredExternalID) != nil {
		t.Fatal("external configuration must start disabled")
	}
	key := "fixture-key-stored-in-memory-only"
	in := Update{
		Mode:     ModeExternal,
		External: ExternalUpdate{External: External{Endpoint: "https://example.invalid/v1", Model: "fixture", CostPerCallCents: 3}, APIKey: &key},
	}
	view, err := svc.Save(in)
	if err != nil || !view.External.KeyConfigured || len(keys) != 1 {
		t.Fatalf("settings not saved and activated: %+v, %v", view, err)
	}
	file, err := os.ReadFile(filepath.Join(dir, "model-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), key) || strings.Contains(string(wire), key) {
		t.Fatal("model key escaped the credential store")
	}
	reloadedRouter := routing.NewRouter(nil, nil)
	restore, err := Open(dir, keys, reloadedRouter)
	if err != nil || !reflect.DeepEqual(restore.Get(), view) || reloadedRouter.AdapterByID(runtime.ConfiguredExternalID) == nil {
		t.Fatalf("restart failed to restore model settings: %+v, %v", restore, err)
	}
	ctx := context.Background()
	req := core.CapabilityRequest{Operation: "general", AllowUpload: true, AllowPaidCall: true, BudgetCapCents: 3}
	if plan, _ := reloadedRouter.Plan(ctx, req); plan.EngineID == runtime.ConfiguredExternalID {
		t.Fatal("provider was selected without explicit task preference")
	}
	req.PreferredEngineID = runtime.ConfiguredExternalID
	req.Inputs = map[string]any{"external_settings_revision": view.External.SettingsRevision}
	if plan, _ := reloadedRouter.Plan(ctx, req); plan.EngineID != runtime.ConfiguredExternalID {
		t.Fatalf("authorized provider was not eligible: %+v", plan)
	}
	req.BudgetCapCents = 2
	if _, adapter := reloadedRouter.Plan(ctx, req); adapter != nil {
		t.Fatal("under-budget provider was eligible")
	}

	in.External.Endpoint = "https://changed.example.invalid"
	in.External.APIKey = nil
	if _, err := restore.Save(in); err == nil {
		t.Fatal("API key remained approved after changing provider endpoint")
	}
	empty := ""
	in.Mode = ModeOffline
	in.External.APIKey = &empty
	view, err = restore.Save(in)
	if err != nil || view.External.KeyConfigured || len(keys) != 0 || reloadedRouter.AdapterByID(runtime.ConfiguredExternalID) != nil {
		t.Fatalf("key was not cleared and route removed: %+v, %v", view, err)
	}
}

func TestLocalModelSettingsRouteTaskTextToExistingLoopbackRuntime(t *testing.T) {
	for _, runtimeKind := range []string{"ollama", "mlx"} {
		t.Run(runtimeKind, func(t *testing.T) {
			var prompts atomic.Int32
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/tags":
					_, _ = w.Write([]byte(`{"models":[{"name":"fixture-model:latest"},{"name":"remote-alias","remote_host":"remote.invalid"}]}`))
				case "/v1/models":
					_, _ = w.Write([]byte(`{"data":[{"id":"fixture-model"}]}`))
				case "/api/generate", "/v1/chat/completions":
					prompts.Add(1)
					var in struct {
						Model    string `json:"model"`
						Prompt   string `json:"prompt"`
						Messages []struct {
							Content string `json:"content"`
						} `json:"messages"`
					}
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
						t.Error(err)
					}
					if runtimeKind == "ollama" {
						if in.Model != "fixture-model:latest" || in.Prompt != "task prompt" {
							t.Errorf("unexpected Ollama input: %+v", in)
						}
						_, _ = w.Write([]byte(`{"response":"draft"}`))
					} else {
						if in.Model != "fixture-model" || len(in.Messages) != 1 || in.Messages[0].Content != "task prompt" {
							t.Errorf("unexpected MLX input: %+v", in)
						}
						_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"draft"}}]}`))
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer fixture.Close()
			router := routing.NewRouter(nil, nil)
			svc, err := Open(t.TempDir(), fixtureKeychain(nil), router)
			if err != nil {
				t.Fatal(err)
			}
			settings := Update{Mode: ModeLocal, Local: Local{Runtime: runtimeKind, Endpoint: fixture.URL, Model: "fixture-model"}}
			if _, err := svc.Save(settings); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			req := core.CapabilityRequest{Operation: "general", LocalOnly: true, Inputs: map[string]any{"prompt": "task prompt"}}
			plan, adapter := router.Plan(ctx, req)
			if adapter == nil || plan.EngineID != "configured-"+runtimeKind {
				t.Fatalf("expected configured local route: %+v", plan)
			}
			receipt, err := adapter.Execute(ctx, req, core.ContextGrant{})
			if err != nil || receipt.ArtifactContent != "draft" || prompts.Load() != 1 {
				t.Fatalf("expected a real local execution receipt: %+v, %v", receipt, err)
			}
			if runtimeKind == "ollama" {
				settings.Local.Model = "remote-alias"
				if _, err := svc.Save(settings); err == nil {
					t.Fatal("an existing model could be replaced outside comparison")
				}
				freshRouter := routing.NewRouter(nil, nil)
				fresh, err := Open(t.TempDir(), fixtureKeychain(nil), freshRouter)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := fresh.Save(settings); err != nil {
					t.Fatal(err)
				}
				_, adapter = freshRouter.Plan(ctx, req)
				if _, err := adapter.Execute(ctx, req, core.ContextGrant{}); err == nil || prompts.Load() != 1 {
					t.Fatal("loopback cloud alias received the task prompt")
				}
			}
			req.Deterministic = true
			if plan, _ := router.Plan(ctx, req); plan.EngineID != "local-deterministic" {
				t.Fatalf("deterministic task was routed to a model: %+v", plan)
			}
		})
	}
}
