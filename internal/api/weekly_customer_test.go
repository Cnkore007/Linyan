package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestWeeklyCustomerScopeThroughTaskAPI(t *testing.T) {
	srv, _, db := newTestServer(t)
	request := func(method, path, body string, status int, dst any) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/tasks"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:10000"
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		if dst != nil {
			if err := json.NewDecoder(bytes.NewReader(w.Body.Bytes())).Decode(dst); err != nil {
				t.Fatal(err)
			}
		}
		return w.Body.String()
	}
	post := func(path, body string, status int, dst any) {
		t.Helper()
		request(http.MethodPost, path, body, status, dst)
	}
	create := func(customer, criteria string) scheduler.RunResult {
		t.Helper()
		var run scheduler.RunResult
		body := fmt.Sprintf(`{"title":"客户周报","goal":"整理周报","kind":"weekly_report","scope":"project:shared","local_only":true,"auto_run":true,"customer_id":%q,"acceptance_criteria":%s}`, customer, criteria)
		post("", body, http.StatusCreated, &run)
		return run
	}
	get := func(id string) scheduler.TaskDetail {
		t.Helper()
		var detail scheduler.TaskDetail
		request(http.MethodGet, "/"+id, "", http.StatusOK, &detail)
		return detail
	}

	post("", `{"title":"周报","kind":"weekly_report","scope":"project:shared","customer_id":"a/b"}`, http.StatusBadRequest, nil)
	first := create("client-a", `["风险放最前面", "仅供审阅"]`)
	inputs, err := db.GetWeeklyReviewInputs(context.Background(), first.Artifact.ID)
	if err != nil || inputs == nil || inputs.Intent == nil || !inputs.Intent.ReviewOnly || !inputs.Intent.RiskFirst ||
		inputs.Intent.CustomerID != "client-a" || !inputs.Intent.End.Equal(first.Task.CreatedAt) || inputs.Intent.TimeZone != "UTC" {
		t.Fatalf("unexpected intent snapshot: %+v (%v)", inputs, err)
	}
	firstPath := "/" + first.Task.ID
	post(firstPath+"/artifacts/"+first.Artifact.ID+"/adopt", fmt.Sprintf(`{"task_revision":%d,"expected_version":%d}`, first.Task.Revision, first.Artifact.Version), http.StatusOK, nil)

	// The adopted layout alone is enough for the same customer.
	matched := create("client-a", `[]`)
	reuse := get(matched.Task.ID).WeeklyReuse
	if len(reuse) != 1 || !reuse[0].Used || reuse[0].ArtifactSHA256 != first.Artifact.ContentSHA256 {
		t.Fatalf("missing exact same-customer reuse: %+v", reuse)
	}
	var history store.DraftHistory
	historyPath := firstPath + "/draft-edits/" + first.Artifact.ID + "/history"
	request(http.MethodGet, historyPath, "", http.StatusOK, &history)
	if len(history.Versions) != 1 || history.Versions[0].ContentSHA256 != reuse[0].ArtifactSHA256 {
		t.Fatalf("history did not return the pinned digest: %+v", history)
	}

	post(firstPath+"/correction", `{"episode_text":"该客户周报先写风险","rule_text":"风险优先","promote_to_rule":true}`, http.StatusOK, nil)
	for _, customer := range []string{"client-b", ""} {
		run := create(customer, `[]`)
		detail := get(run.Task.ID)
		if !strings.Contains(run.Artifact.Content, "未找到该客户上期已采纳终稿") || strings.Index(run.Artifact.Content, "## 风险与待确认") < strings.Index(run.Artifact.Content, "## 本周变更") {
			t.Fatalf("layout crossed customer boundary %q: %s", customer, run.Artifact.Content)
		}
		for _, entry := range detail.WeeklyReuse {
			if entry.Kind == "adopted_template" || entry.Kind == "project_rule" {
				t.Fatalf("customer %q received another customer's source: %+v", customer, entry)
			}
		}
	}

	post(firstPath+"/revise", `{"expected_revision":999,"customer_id":"client-b"}`, http.StatusBadRequest, nil)
	var revised struct {
		Task core.Task `json:"task"`
	}
	post(firstPath+"/revise", fmt.Sprintf(`{"expected_revision":%d,"customer_id":"client-b"}`, first.Task.Revision), http.StatusOK, &revised)
	if revised.Task.Revision != first.Task.Revision+1 || revised.Task.ActiveRunID != "" || revised.Task.Metadata["customer_id"] != "client-b" {
		t.Fatalf("customer revision was not applied exactly: %+v", revised.Task)
	}
	request(http.MethodGet, historyPath, "", http.StatusNotFound, nil)
	if old, err := db.GetDraftVersion(context.Background(), first.Task.ID, first.Artifact.ID, first.Artifact.Version); err != nil || old.ContentSHA256 != first.Artifact.ContentSHA256 {
		t.Fatalf("customer revision modified the old stored draft: %+v (%v)", old, err)
	}
}
