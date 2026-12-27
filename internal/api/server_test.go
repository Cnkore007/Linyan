package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestAPIHealthAndCleanOverview(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mem := memory.New(st)
	ranker := learning.New(st)
	sk := skills.NewRegistry(st, ranker)
	_ = sk.SeedBuiltins(context.Background())
	gov := governor.New(governor.DefaultConfig())
	router := routing.NewRouter(gov, ranker, runtime.NewLocalDeterministicAdapter("local-deterministic"))
	sched := scheduler.New(st, mem, sk, ranker, gov, router)
	srv := NewServer(st, mem, sk, ranker, gov, sched, t.TempDir(), "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/health")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("health failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	resp, err = http.Post(ts.URL+"/api/demo/seed", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil || resp.StatusCode != 404 && resp.StatusCode != 405 {
		t.Fatalf("demo route must be unavailable: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	for method, paths := range map[string][]string{
		http.MethodGet:  {"/api/sect", "/api/sect/expiring"},
		http.MethodPost: {"/api/sect/evaluate", "/api/sect/sync"},
	} {
		for _, path := range paths {
			req := httptest.NewRequest(method, path, nil)
			req.RemoteAddr = "127.0.0.1:12345"
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("retired endpoint %s %s returned %d", method, path, rec.Code)
			}
		}
	}
	resp, err = http.Get(ts.URL + "/api/eval/cases")
	if err != nil {
		t.Fatal(err)
	}
	var rows []any
	err = json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || rows == nil || len(rows) != 0 {
		t.Fatal("expected an empty array for evaluation cases")
	}
	resp, err = http.Get(ts.URL + "/api/overview")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("overview failed: resp=%v err=%v", resp, err)
	}
	var ov map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&ov)
	_ = resp.Body.Close()
	if _, exists := ov["sect_count"]; exists {
		t.Fatal("retired account metadata in overview")
	}
	if ov["memory_count"].(float64) != 0 || len(ov["tasks"].([]any)) != 0 || len(ov["projects"].([]any)) != 0 {
		t.Fatalf("expected an empty workspace, got %+v", ov)
	}
}
