package scheduler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

func TestLocalModelPauseAndResumePublishesOneCompleteDraft(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	sc.gov.UpdateSignals(governor.Signals{
		Activities: []governor.Activity{governor.ActivityIdleStable}, FreeMemMiB: 12288, OnACPower: true,
		NoInputSince: now.Add(-2 * time.Minute), StableSince: now.Add(-2 * time.Minute),
	})

	fullDraft := strings.Repeat("资料条目：已核对原始材料。\n", 400)
	started, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"fixture-local:7b"}]}`))
		case "/api/generate":
			if requests.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
				_ = json.NewEncoder(w).Encode(map[string]any{"response": fullDraft, "done": true, "done_reason": "stop"})
			case <-r.Context().Done():
			case <-ctx.Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	sc.router.SetConfiguredModel(device.NewLocalModelAdapter(device.LocalRuntimeConfig{
		Runtime: device.RuntimeOllama, Endpoint: backend.URL, Model: "fixture-local:7b",
	}))
	task, err := sc.CreateTask(ctx, core.Task{
		Kind: core.TaskKindGeneral, Goal: "整理完整资料清单", LocalOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	type response struct {
		result RunResult
		err    error
	}
	finished := make(chan response, 1)
	go func() {
		res, err := sc.RunTask(ctx, task.ID, RunOptions{PreferredEngineID: runtime.ConfiguredOllamaID})
		finished <- response{res, err}
	}()
	select {
	case <-started:
	case res := <-finished:
		t.Fatalf("request failed before generation: %v", res.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	active, err := st.GetTask(ctx, task.ID)
	if err != nil || active.Status != core.TaskStatusRunning || sc.gov.Status().InFlightReservedMiB != 2048 {
		t.Fatalf("model started without a running task and reservation: %+v, %v", active, err)
	}
	if _, err := sc.RunTask(ctx, task.ID, RunOptions{}); err == nil {
		t.Fatal("a concurrent run was admitted")
	}
	sc.gov.UpdateSignals(governor.Signals{Activities: []governor.Activity{governor.ActivityMeeting}, FreeMemMiB: 12288, OnACPower: true})
	paused, err := sc.PauseTask(ctx, task.ID)
	if err != nil || paused.Status != core.TaskStatusPaused {
		t.Fatalf("pause blocked during meeting: %+v, %v", paused, err)
	}
	close(release)
	res := <-finished
	if res.err != nil || res.result.Task.Status != core.TaskStatusPaused || res.result.Artifact.ID != "" {
		t.Fatalf("paused task published before resume: %+v, %v", res.result.Task, res.err)
	}
	if sc.gov.Status().InFlightReservedMiB != 0 {
		t.Fatal("model reservation leaked after completion")
	}
	before, err := st.ListArtifactsByTask(ctx, task.ID)
	if err != nil || len(before) != 0 {
		t.Fatalf("paused result already published: %d artifacts, %v", len(before), err)
	}

	// Reconstructing the scheduler discards all live run state. Resume only reads SQLite.
	sc.router.SetConfiguredModel(nil)
	resumed := New(st, sc.mem, sc.skills, sc.ranker, sc.gov, sc.router)
	result, err := resumed.RunTask(ctx, task.ID, RunOptions{})
	if err != nil || result.Task.Status != core.TaskStatusCompleted || result.Run.ID != active.ActiveRunID || result.Artifact.Content != fullDraft {
		t.Fatalf("resume did not publish the original complete draft: status=%s run=%s bytes=%d error=%v",
			result.Task.Status, result.Run.ID, len(result.Artifact.Content), err)
	}
	arts, err := st.ListArtifactsByTask(ctx, task.ID)
	if err != nil || len(arts) != 1 || requests.Load() != 1 {
		t.Fatalf("resume duplicated work: artifacts=%d requests=%d error=%v", len(arts), requests.Load(), err)
	}
}
