package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestDraftEditAPIRequiresConfirmedBatchAndSupportsUndo(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	task := core.Task{ID: "draft-task", Scope: "personal", Revision: 1, Status: core.TaskStatusPending}
	if err := st.UpsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		artifact := core.Artifact{ID: id, TaskID: task.ID, Version: 1, Content: "原稿"}
		if err := st.UpsertArtifact(ctx, artifact); err != nil {
			t.Fatal(err)
		}
	}
	srv := &Server{store: st, mux: http.NewServeMux()}
	srv.registerRecoveryRoutes()
	request := func(method, path string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:41930/api/tasks/"+task.ID+"/draft-edits/"+path, bytes.NewReader(data))
		req.RemoteAddr = "127.0.0.1:1024"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	params := draftEditRequest{TaskRevision: 1, Edits: []store.DraftEdit{
		{ArtifactID: "a", ExpectedVersion: 1, Content: "新稿 a"}, {ArtifactID: "b", ExpectedVersion: 1, Content: "新稿 b"},
	}}
	request(http.MethodPost, "apply", params, http.StatusConflict)
	response := request(http.MethodPost, "preview", params, http.StatusOK)
	var preview store.DraftPreview
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || len(preview.Changes) != 2 || preview.Changes[0].Before != "原稿" {
		t.Fatalf("preview omitted actual draft text: %+v %v", preview, err)
	}
	params.PreviewToken = preview.PreviewToken
	request(http.MethodPost, "apply", params, http.StatusOK)
	request(http.MethodPost, "undo", map[string]any{"task_revision": 1, "artifact_id": "a", "expected_version": 2}, http.StatusOK)
	response = request(http.MethodGet, "a/history", nil, http.StatusOK)
	var history store.DraftHistory
	if err := json.Unmarshal(response.Body.Bytes(), &history); err != nil || history.CanUndo || len(history.Versions) != 3 || history.Versions[0].Content != "原稿" {
		t.Fatalf("history did not reflect restored draft: %+v %v", history, err)
	}
}
