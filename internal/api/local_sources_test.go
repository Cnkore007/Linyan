package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestLocalSourceTaskRoutesUsePersistedEvidence(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mem := memory.New(st)
	ranker := learning.New(st)
	sk := skills.NewRegistry(st, ranker)
	sec := sect.NewLedger(st)
	gov := governor.New(governor.DefaultConfig())
	router := routing.NewRouter(gov, ranker, runtime.NewLocalDeterministicAdapter("local-deterministic"))
	sched := scheduler.New(st, mem, sk, ranker, sec, gov, router)
	srv := NewServer(st, mem, sk, ranker, sec, gov, sched, t.TempDir(), "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(root, "status.md")
	if err := os.WriteFile(fixture, []byte("source-backed delivery milestone"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPairedDevice(context.Background(), store.PairedDevice{
		ID: "remote-fixture", TokenHash: hashToken("remote-capability"),
	}); err != nil {
		t.Fatal(err)
	}
	srv.SetAuthConfig(AuthConfig{AllowRemote: true, DesktopToken: "local-capability"})

	do := func(method, path, remote, origin string, data any) *httptest.ResponseRecorder {
		t.Helper()
		encoded, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "http://127.0.0.1:41930"+path, bytes.NewReader(encoded))
		r.RemoteAddr = remote
		r.Header.Set("Origin", origin)
		token := "remote-capability"
		if IsLoopbackAddr(remote) {
			token = "local-capability"
		}
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		return w
	}
	const local, remote = "127.0.0.1:50000", "192.0.2.1:50000"
	w := do(http.MethodGet, "/api/overview", local, "", nil)
	var overview map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"projects", "tasks", "waiting"} {
		if string(overview[key]) != "[]" {
			t.Fatalf("fresh overview %s must be an array: %s", key, overview[key])
		}
	}
	w = do(http.MethodPost, "/api/tasks", local, "", map[string]any{"goal": "pending draft"})
	var pending struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &pending); err != nil || w.Code != http.StatusCreated || pending.ID == "" {
		t.Fatalf("could not prepare pending task: %d, %s", w.Code, w.Body.String())
	}
	w = do(http.MethodGet, "/api/tasks/"+pending.ID, local, "", nil)
	var detail map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"runs", "artifacts", "evidences", "actions", "grants", "waiting"} {
		if string(detail[key]) != "[]" {
			t.Fatalf("pending task detail %s must be an array: %s", key, detail[key])
		}
	}
	input := map[string]any{
		"goal": "weekly report", "auto_run": true, "has_template": true,
		"local_sources": []localsource.Selection{{Kind: "folder", Path: root}},
	}
	for _, tc := range []struct{ remote, origin string }{{remote, ""}, {local, "http://localhost.evil"}} {
		w := do(http.MethodPost, "/api/tasks", tc.remote, tc.origin, input)
		if w.Code != http.StatusForbidden {
			t.Fatalf("unexpected source access: %d %s", w.Code, w.Body.String())
		}
	}
	w = do(http.MethodPost, "/api/tasks", local, "null", input)
	if w.Code != http.StatusCreated {
		t.Fatalf("create with source: %d %s", w.Code, w.Body.String())
	}
	var run scheduler.RunResult
	if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	if !run.Task.LocalOnly || !strings.Contains(run.Artifact.Content, "source-backed delivery milestone") ||
		strings.Contains(run.Artifact.Content, "本周核心功能变更已合并") || len(run.Artifact.Sources) < 2 {
		t.Fatalf("unexpected weekly draft: %#v", run.Artifact)
	}
	path := "/api/tasks/" + run.Task.ID
	w = do(http.MethodGet, path, remote, "", nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("remote could access source detail: %d %s", w.Code, w.Body.String())
	}
	w = do(http.MethodGet, "/api/tasks", remote, "", nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), run.Task.ID) {
		t.Fatalf("remote list exposed source task: %d %s", w.Code, w.Body.String())
	}
	w = do(http.MethodPost, path+"/run", local, "", scheduler.RunOptions{})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "source-backed delivery milestone") {
		t.Fatalf("rerun lost saved source evidence: %d %s", w.Code, w.Body.String())
	}
	input["goal"] = "prepare a draft"
	w = do(http.MethodPost, "/api/tasks", local, "", input)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), "source-backed delivery milestone") {
		t.Fatalf("normal task did not use source: %d %s", w.Code, w.Body.String())
	}
}
