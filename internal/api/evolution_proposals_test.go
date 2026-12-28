package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestEvolutionProposalHostLocalConsentAndFrozenReplay(t *testing.T) {
	const project, customer = "proposal-private-project", "proposal-private-customer"
	ids := []string{"private-development", "private-holdout-a", "private-holdout-b"}
	srv, _, db := newTestServer(t)
	srv.SetAuthConfig(AuthConfig{AllowRemote: true, DesktopToken: "proposal-desktop-token"})
	if err := db.UpsertPairedDevice(t.Context(), store.PairedDevice{ID: "proposal-paired", TokenHash: hashToken("proposal-paired-token")}); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	for i, id := range ids {
		saveEvolutionProposalFixture(t, db, project, customer, id, cutoff.AddDate(0, 0, -i*14), i+1)
	}
	now := time.Now().UTC()
	srv.gov.UpdateSignals(governor.Signals{
		Activities: []governor.Activity{governor.ActivityIdleStable}, FreeMemMiB: 12000, OnACPower: true,
		Thermal: governor.ThermalNominal, NoInputSince: now.Add(-10 * time.Minute), StableSince: now.Add(-10 * time.Minute), ObservedAt: now,
	})
	var calls atomic.Int32
	var fail atomic.Bool
	var prompt atomic.Value
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			fmt.Fprint(w, `{"models":[{"name":"configured:latest"},{"name":"selected:latest"},{"name":"cloud:cloud"},{"name":"remote-alias","remote_host":"https://forbidden.invalid"}]}`)
		case "/api/generate":
			calls.Add(1)
			var request struct {
				Model  string `json:"model"`
				Prompt string `json:"prompt"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "selected:latest" {
				t.Errorf("unexpected model generation request: %+v, %v", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			prompt.Store(request.Prompt)
			if fail.Load() {
				fmt.Fprint(w, `{"error":"private provider error"}`)
				return
			}
			response := `{"general":{"type":"workflow_template","operation":"review_risks"},"domain":{"type":"workflow_template","operation":"review_evidence"}}`
			_ = json.NewEncoder(w).Encode(map[string]any{"response": response, "done": true})
		default:
			t.Errorf("unexpected runtime request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer modelServer.Close()
	settings, err := modelsettings.Open(t.TempDir(), keychain.New("com.cnkore.linyan.proposal-test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	local := modelsettings.Local{Runtime: "ollama", Endpoint: modelServer.URL, Model: "configured:latest"}
	if _, err := settings.Save(modelsettings.Update{Mode: modelsettings.ModeLocal, Local: local}); err != nil {
		t.Fatal(err)
	}
	srv.SetModelSettings(settings)
	request := func(method, path string, body any, paired bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "http://127.0.0.1:41930/api/evolution/"+path, strings.NewReader(string(payload)))
		r.RemoteAddr = "127.0.0.1:40000"
		token := "proposal-desktop-token"
		if paired {
			r.RemoteAddr = "192.0.2.22:40000"
			token = "proposal-paired-token"
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != status || (strings.HasPrefix(path, "proposals") && w.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("%s %s returned %d, headers %+v, body %s; want %d", method, path, w.Code, w.Header(), w.Body, status)
		}
		return w
	}
	request("GET", "proposals/models", nil, true, http.StatusForbidden)
	w := request("GET", "proposals/models", nil, false, http.StatusOK)
	var choices struct {
		Models []evolutionProposalModel `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &choices); err != nil || len(choices.Models) != 2 || choices.Models[1].Label != "selected:latest" {
		t.Fatalf("discovered model choices %+v: %v", choices, err)
	}
	selection := map[string]any{
		"project_id": project, "development_task_ids": ids[:1], "holdout_task_ids": ids[1:],
		"expected_revisions": map[string]int{ids[0]: 1, ids[1]: 1, ids[2]: 1},
	}
	previewRequest := make(map[string]any)
	for key, value := range selection {
		previewRequest[key] = value
	}
	previewRequest["model_id"] = "remote-alias"
	request("POST", "proposals/preview", previewRequest, false, http.StatusUnprocessableEntity)
	previewRequest["model_id"] = choices.Models[1].ID
	request("POST", "proposals/preview", previewRequest, true, http.StatusForbidden)
	preview := func() string {
		w := request("POST", "proposals/preview", previewRequest, false, http.StatusOK)
		var view struct {
			Token    string                             `json:"preview_token"`
			Expires  time.Time                          `json:"expires_at"`
			ModelID  string                             `json:"model_id"`
			Evidence learning.EvolutionProposalEvidence `json:"evidence"`
		}
		want := learning.EvolutionProposalEvidence{DevelopmentCases: 1, VerificationCases: 1, ChangeRows: 1, PendingRows: 1, CheckedJobs: 1}
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view.Token == "" || !view.Expires.After(time.Now()) ||
			view.ModelID != choices.Models[1].ID || view.Evidence != want {
			t.Fatalf("preview %+v: %v, want evidence %+v", view, err, want)
		}
		return view.Token
	}
	confirm := map[string]any{"preview_token": preview(), "confirmed": false}
	request("POST", "proposals", confirm, false, http.StatusForbidden)
	confirm["confirmed"] = true
	request("POST", "proposals", confirm, true, http.StatusForbidden)
	srv.gov.SetManualMode(governor.ManualForegroundFirst)
	request("POST", "proposals", confirm, false, http.StatusConflict)
	srv.gov.SetManualMode(governor.ManualNone)
	if calls.Load() != 0 {
		t.Fatalf("inference ran before consent and admission: %d", calls.Load())
	}
	w = request("POST", "proposals", confirm, false, http.StatusOK)
	var result struct {
		Token      string                       `json:"proposal_token"`
		Candidates []learning.EvolutionProposal `json:"candidates"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Token == "" || len(result.Candidates) != 2 {
		t.Fatalf("proposal result %+v: %v", result, err)
	}
	request("POST", "proposals", confirm, false, http.StatusConflict)
	if calls.Load() != 1 {
		t.Fatalf("confirmed inference count %d, want 1", calls.Load())
	}
	serialized, _ := prompt.Load().(string)
	for _, private := range append(ids, customer, project, "private-prose", "example.invalid", "artifact-", "holdout") {
		if strings.Contains(serialized, private) {
			t.Fatalf("model input exposed %q: %s", private, serialized)
		}
	}
	_, stats, ok := strings.Cut(serialized, "Aggregate development evidence: ")
	var modelInput map[string]int
	want := map[string]int{"development_cases": 1, "verification_cases": 1, "rework_cases": 0,
		"change_rows": 1, "pending_rows": 1, "conflict_rows": 0, "checked_jobs": 1, "release_receipts": 0}
	if err := json.Unmarshal([]byte(stats), &modelInput); !ok || err != nil || !reflect.DeepEqual(modelInput, want) {
		t.Fatalf("model evidence %q: %v, want %v", stats, err, want)
	}
	selection["confirmed"], selection["proposal_token"] = false, result.Token
	request("POST", "replay", selection, false, http.StatusForbidden)
	selection["confirmed"] = true
	selection["development_task_ids"], selection["holdout_task_ids"] = ids[1:2], []string{ids[0], ids[2]}
	request("POST", "replay", selection, false, http.StatusConflict)
	var replayCount int
	if err := db.Queries().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM evolution_replays`).Scan(&replayCount); err != nil || replayCount != 0 {
		t.Fatalf("preview or proposal wrote replay records: %d, %v", replayCount, err)
	}
	selection["development_task_ids"], selection["holdout_task_ids"] = ids[:1], ids[1:]
	request("POST", "replay", selection, false, http.StatusOK)
	request("POST", "replay", selection, false, http.StatusConflict)
	if mode, saved := settings.LocalSnapshot(); mode != modelsettings.ModeLocal || saved != local {
		t.Fatalf("proposal changed configured model: %s, %+v", mode, saved)
	}
	stale := preview()
	changed, err := db.GetTask(t.Context(), ids[2])
	if err != nil || changed == nil {
		t.Fatalf("holdout not found: %v", err)
	}
	changed.Revision++
	if err := db.UpsertTask(t.Context(), *changed); err != nil {
		t.Fatal(err)
	}
	request("POST", "proposals", map[string]any{"preview_token": stale, "confirmed": true}, false, http.StatusConflict)
	if calls.Load() != 1 {
		t.Fatalf("stale preview called inference: %d", calls.Load())
	}
	changed.Revision--
	if err := db.UpsertTask(t.Context(), *changed); err != nil {
		t.Fatal(err)
	}
	request("POST", "proposals", map[string]any{"preview_token": stale, "confirmed": true}, false, http.StatusConflict)
	fail.Store(true)
	w = request("POST", "proposals", map[string]any{"preview_token": preview(), "confirmed": true}, false, http.StatusBadGateway)
	if calls.Load() != 2 || strings.Contains(w.Body.String(), "private provider error") {
		t.Fatalf("provider failure exposed raw response or changed inference count: %d, %s", calls.Load(), w.Body)
	}
	delete(selection, "proposal_token")
	request("POST", "replay", selection, false, http.StatusOK)
	if calls.Load() != 2 {
		t.Fatalf("built-in replay dispatched inference: %d", calls.Load())
	}
}

func saveEvolutionProposalFixture(t *testing.T, db *store.Store, project, customer, id string, cutoff time.Time, changes int) {
	t.Helper()
	task := core.Task{ID: id, ProjectID: project, Scope: "project:" + project, Kind: core.TaskKindWeeklyReport,
		Goal: "private-prose", Revision: 1, Status: core.TaskStatusWaitingUser, ActiveRunID: "run-" + id,
		CreatedAt: cutoff, Metadata: map[string]any{"customer_id": customer}}
	artifact := core.Artifact{ID: "artifact-" + id, TaskID: id, RunID: task.ActiveRunID, Scope: task.Scope,
		Version: 1, Kind: "markdown_draft", Content: "# Report\n\n- 已上线"}
	artifact.ContentSHA256 = learning.ExecutionDigest([]byte(artifact.Content))
	var commits []string
	for i := range changes {
		source := fmt.Sprintf("%s-%d", id, i)
		commits = append(commits, fmt.Sprintf(`{"source_id":"change-%s","project_id":"%s","version":"revision-%s","merged_at":"%s","summary":"private-prose","checks":[{"source_id":"check-%s","name":"CI","conclusion":"success","source_url":"https://example.invalid/%s","sha":"revision-%s"}]}`,
			source, project, source, cutoff.Add(-time.Hour).Format(time.RFC3339), source, source, source))
	}
	evidence, _, err := scheduler.RunBlindVerification(scheduler.BlindReviewInput{Task: task, Artifact: artifact,
		Grant: core.ContextGrant{RunID: task.ActiveRunID, Role: "reviewer", HideAuthorClaims: true}, RawCommits: commits, EvidenceAsOf: cutoff})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, save := range []func() error{
		func() error { return db.UpsertTask(ctx, task) },
		func() error {
			return db.UpsertRun(ctx, core.Run{ID: task.ActiveRunID, TaskID: id, TaskRevision: 1, EngineID: "local-deterministic", Status: task.Status})
		},
		func() error { return db.UpsertArtifact(ctx, artifact) },
		func() error { return db.InsertEvidence(ctx, evidence) },
		func() error {
			return db.InsertWeeklyReviewInputs(ctx, artifact.ID, store.WeeklyReviewInputs{Scope: task.Scope, Goal: &task.Goal,
				TaskRevision: 1, AsOf: cutoff, RawCommits: commits, Intent: &store.WeeklyIntentSnapshot{ProjectID: project, CustomerID: customer}})
		},
	} {
		if err := save(); err != nil {
			t.Fatal(err)
		}
	}
}
