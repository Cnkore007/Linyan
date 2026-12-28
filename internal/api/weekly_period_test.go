package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

func TestWeeklySelectedPeriodThroughTaskAPI(t *testing.T) {
	srv, _, db := newTestServer(t)
	post := func(path, body string, status int, result any) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/tasks"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:10000"
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s returned %d, want %d: %s", path, w.Code, status, w.Body)
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	change := func(id, mergedAt string) string {
		return fmt.Sprintf(`{"source_id":%q,"project_id":"dates","version":%q,"summary":%q,"merged_at":%q}`, id, id, id, mergedAt)
	}
	const period = `{"start":"2024-03-10","end":"2024-03-10","time_zone":"America/New_York"}`
	const tomorrow = `{"start":"2024-03-11","end":"2024-03-11","time_zone":"America/New_York"}`
	const create = `{"title":"自选日期周报","kind":"weekly_report","scope":"project:dates","local_only":true,"auto_run":true,`
	post("", create+`"weekly_period":{"start":"2024-03-11","end":"2024-03-10","time_zone":"America/New_York"}}`, http.StatusBadRequest, nil)
	post("", create+`"weekly_period":{"start":"2024-03-10","end":"2024-03-10","time_zone":"Local"}}`, http.StatusBadRequest, nil)
	post("", `{"title":"普通任务","kind":"general","weekly_period":`+period+`}`, http.StatusBadRequest, nil)
	changes := []string{
		change("too-early", "2024-03-10T04:59:59Z"),
		change("at-start", "2024-03-10T05:00:00Z"),
		change("final-second", "2024-03-11T03:59:59Z"),
		change("next-day-start", "2024-03-11T04:00:00Z"),
		"undated legacy record",
	}
	commits, err := json.Marshal(changes)
	if err != nil {
		t.Fatal(err)
	}
	var first scheduler.RunResult
	post("", create+`"weekly_period":`+period+`,"raw_commits":`+string(commits)+`}`, http.StatusCreated, &first)
	content := first.Artifact.Content
	if !strings.Contains(content, "2024-03-10 至 2024-03-10（America/New_York）") ||
		!strings.Contains(content, "at-start") || !strings.Contains(content, "final-second") ||
		strings.Contains(content, "too-early") || strings.Contains(content, "next-day-start") || strings.Contains(content, "undated legacy record") ||
		first.Evidence.Verdict == "fail" {
		t.Fatalf("unexpected report or verification: %s %+v", content, first.Evidence)
	}
	inputs, err := db.GetWeeklyReviewInputs(context.Background(), first.Artifact.ID)
	if err != nil || inputs == nil || inputs.Intent == nil || !inputs.Intent.EndExclusive ||
		inputs.Intent.End.Sub(inputs.Intent.Start) != 23*time.Hour || inputs.Intent.TimeZone != "America/New_York" {
		t.Fatalf("selected DST period was not frozen: %+v (%v)", inputs, err)
	}

	path := "/" + first.Task.ID
	post(path+"/revise", `{"weekly_period":`+tomorrow+`}`, http.StatusBadRequest, nil)
	var revision struct {
		Task core.Task `json:"task"`
	}
	post(path+"/revise", `{"goal":"保留周期"}`, http.StatusOK, &revision)
	if saved := weekly.TaskPeriod(revision.Task); saved == nil || saved.Start != "2024-03-10" {
		t.Fatalf("omitted period was not preserved: %+v", saved)
	}
	post(path+"/revise", fmt.Sprintf(`{"expected_revision":%d,"weekly_period":%s}`, revision.Task.Revision, tomorrow), http.StatusOK, &revision)
	var second scheduler.RunResult
	post(path+"/run", `{"RawCommits":`+string(commits)+`}`, http.StatusOK, &second)
	if second.Evidence.Verdict == "fail" || !strings.Contains(second.Artifact.Content, "next-day-start") ||
		strings.Contains(second.Artifact.Content, "at-start") || strings.Contains(second.Artifact.Content, "final-second") {
		t.Fatalf("new revision did not apply selected dates: %s %+v", second.Artifact.Content, second.Evidence)
	}
	old, err := db.GetWeeklyReviewInputs(context.Background(), first.Artifact.ID)
	if err != nil || old == nil || old.Intent == nil || !old.Intent.End.Equal(inputs.Intent.End) {
		t.Fatalf("historical frozen period changed: %+v (%v)", old, err)
	}
	currentRevision := revision.Task.Revision
	revision.Task = core.Task{}
	post(path+"/revise", fmt.Sprintf(`{"expected_revision":%d,"weekly_period":null}`, currentRevision), http.StatusOK, &revision)
	if weekly.TaskPeriod(revision.Task) != nil {
		t.Fatalf("explicit null did not clear the period: %+v", revision.Task.Metadata)
	}
}
