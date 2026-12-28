package api

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestVoicePlaybackRequiresCurrentVerifiedArtifact(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	task := core.Task{ID: "task", Kind: core.TaskKindWeeklyReport, Scope: "project:test", ProjectID: "test", Revision: 2, ActiveRunID: "run", Status: core.TaskStatusCompleted}
	run := core.Run{ID: "run", TaskID: task.ID, TaskRevision: 2, Status: core.TaskStatusCompleted}
	content := "## 说明\n- 已确认此次变更。仍未执行发布。\n- 版本 V1.2–V1.3 待确认。"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	artifact := core.Artifact{ID: "art", TaskID: task.ID, Scope: task.Scope, RunID: run.ID, Version: 2, Kind: "markdown_draft", Content: content, ContentSHA256: digest}
	evidence := core.Evidence{ID: "ev", TaskID: task.ID, RunID: run.ID, ArtifactID: artifact.ID, ArtifactVersion: 2,
		ArtifactContentSHA256: digest, IndependentReview: true, Verdict: "pass", InputDigest: "review-input-digest", CreatedAt: time.Now().UTC()}
	for _, err := range []error{db.UpsertTask(ctx, task), db.UpsertRun(ctx, run), db.UpsertArtifact(ctx, artifact), db.InsertEvidence(ctx, evidence)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	s := NewServer(db, nil, nil, nil, nil, nil, t.TempDir(), "")
	s.SetAuthConfig(AuthConfig{DesktopToken: "voice-fixture-token"})
	handler := s.Handler()
	get := func(index int, credential, peer string) *httptest.ResponseRecorder {
		t.Helper()
		target := fmt.Sprintf("http://127.0.0.1:41930/api/tasks/task/voice-playback?task_revision=2&artifact_id=art&artifact_version=2&content_sha256=%s&sentence=%d", digest, index)
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.RemoteAddr = peer
		if credential != "" {
			r.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	check := func(status, index int, credential, peer, text string) {
		t.Helper()
		w := get(index, credential, peer)
		if w.Code != status || (status != http.StatusUnauthorized && w.Header().Get("Cache-Control") != "no-store") ||
			(text != "" && !strings.Contains(w.Body.String(), text)) || strings.Contains(w.Body.String(), "V1.2") {
			t.Fatalf("unexpected playback response %d %s, cache=%q", w.Code, w.Body.String(), w.Header().Get("Cache-Control"))
		}
	}
	const token, local = "voice-fixture-token", "127.0.0.1:12345"
	check(401, 0, "", local, "")
	check(401, 0, token, "192.0.2.1:12345", "")
	check(200, 0, token, local, "已确认此次变更。")
	check(200, 1, token, local, "仍未执行发布。")
	check(200, 2, token, local, `"done":true`)

	latest := evidence
	latest.ID, latest.Verdict, latest.CreatedAt = "newer", "warn", evidence.CreatedAt.Add(time.Second)
	if err := db.InsertEvidence(ctx, latest); err != nil {
		t.Fatal(err)
	}
	check(409, 0, token, local, "")
	latest.Verdict = "pass"
	if err := db.InsertEvidence(ctx, latest); err != nil {
		t.Fatal(err)
	}

	task.Status = core.TaskStatusPaused
	if err := db.UpsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	check(409, 0, token, local, "")
	task.Status = core.TaskStatusCompleted
	if err := db.UpsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}

	artifact.Content += "\n疑似被替换。"
	if err := db.UpsertArtifact(ctx, artifact); err != nil {
		t.Fatal(err)
	}
	check(409, 0, token, local, "")
	artifact.Content = content
	if err := db.UpsertArtifact(ctx, artifact); err != nil {
		t.Fatal(err)
	}

	if err := db.UpsertPolicy(ctx, core.Policy{ID: "policy", Scope: task.Scope, ForbiddenTerms: []string{"此次变更"}}); err != nil {
		t.Fatal(err)
	}
	check(409, 0, token, local, "")
}

func TestVoicePlaybackLeavesTechnicalAndUncertainTextOnScreen(t *testing.T) {
	markup := "- 已完成核对。\n- 预计下周发布。\n- 接口 API 已通过。\n- 支持 3–5 位。\n```markdown\n隐藏代码内容。\n```\n    隐藏缩进代码。\n> 引用不单独播报。\n一行没有完整句子\n"
	got := spokenSentences(markup)
	if len(got) != 1 || got[0] != "已完成核对。" {
		t.Fatalf("unexpected spoken projection: %q", got)
	}
}
