package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/scheduler"
)

func TestAdoptionEndpointPinsSelectedTaskArtifact(t *testing.T) {
	srv, _, _ := newTestServer(t)
	ctx := context.Background()
	task, err := srv.sched.CreateTask(ctx, core.Task{Title: "客户周报", Scope: "project:a", LocalOnly: true, Kind: core.TaskKindWeeklyReport})
	if err != nil {
		t.Fatal(err)
	}
	other, err := srv.sched.CreateTask(ctx, core.Task{Title: "其它周报", Scope: "project:b", LocalOnly: true, Kind: core.TaskKindWeeklyReport})
	if err != nil {
		t.Fatal(err)
	}
	run, err := srv.sched.RunTask(ctx, task.ID, scheduler.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		taskID          string
		version, status int
	}{
		{other.ID, run.Artifact.Version, http.StatusNotFound},
		{task.ID, run.Artifact.Version + 1, http.StatusConflict},
		{task.ID, run.Artifact.Version, http.StatusOK},
		{task.ID, run.Artifact.Version, http.StatusOK},
	} {
		path := "/api/tasks/" + tc.taskID + "/artifacts/" + run.Artifact.ID + "/adopt"
		body := fmt.Sprintf(`{"task_revision":%d,"expected_version":%d}`, task.Revision, tc.version)
		w := request(http.MethodPost, path, body)
		if w.Code != tc.status {
			t.Fatalf("POST %s returned %d, want %d, body %s", path, w.Code, tc.status, w.Body)
		}
		if tc.status == http.StatusOK {
			var pin memory.PinnedRef
			if err := json.Unmarshal(w.Body.Bytes(), &pin); err != nil || !pin.Locked || !memory.VerifyPin(pin, run.Artifact) {
				t.Fatalf("adoption returned wrong version: %+v, %v", pin, err)
			}
		}
	}
	w := request(http.MethodGet, "/api/tasks/"+task.ID, "")
	var detail scheduler.TaskDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil || w.Code != http.StatusOK || len(detail.Adoptions) != 1 || !memory.VerifyPin(detail.Adoptions[0], run.Artifact) {
		t.Fatalf("task detail did not retain one version pin: %d, %s, %v", w.Code, w.Body, err)
	}
}
