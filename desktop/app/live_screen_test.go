package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLiveScreenVerifiesLocalReadiness(t *testing.T) {
	const liveToken = "0123456789abcdefghijklmnopqrstuv"
	const otherToken = "0123456789ABCDEFGHIJKLMNOPQRSTUV"
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Error("readiness must use only the fixed health path")
		}
		fmt.Fprintf(w, `{"instance":"%x"}`, sha256.Sum256([]byte(liveToken)))
	}))
	defer service.Close()

	path := filepath.Join(t.TempDir(), "voice.url")
	for _, test := range []struct {
		name string
		url  string
		mode os.FileMode
		ok   bool
	}{
		{"matching service", service.URL + "/#" + liveToken, 0600, true},
		{"mismatched service", service.URL + "/#" + otherToken, 0600, false},
		{"non-loopback URL", "http://example.com:80/#" + liveToken, 0600, false},
		{"path injection", service.URL + "/other#" + liveToken, 0600, false},
		{"public state file", service.URL + "/#" + liveToken, 0644, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(test.url), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, test.mode); err != nil {
				t.Fatal(err)
			}
			target, err := verifiedLiveScreenURL(t.Context(), path)
			if (err == nil) != test.ok {
				t.Fatalf("target = %v, error = %v", target, err)
			}
			if test.ok && target.String() != test.url {
				t.Fatal("trusted URL changed")
			}
		})
	}
}

func TestNativeLiveScreenDraftRequiresExplicitStaging(t *testing.T) {
	desktop := &DesktopLiveScreen{ctx: context.Background()}
	if err := desktop.StageLiveScreenDraft(); err == nil {
		t.Fatal("accepted draft without a live session")
	}
	desktop.session = &liveVoiceSession{lastWords: "给我的任务草稿"}
	if desktop.GetLiveScreenDraft().ID != "" {
		t.Fatal("automatically staged recognized speech")
	}
	if err := desktop.StageLiveScreenDraft(); err != nil {
		t.Fatal(err)
	}
	draft := desktop.GetLiveScreenDraft()
	if draft.ID == "" || draft.Text != "给我的任务草稿" {
		t.Fatalf("invalid draft: %+v", draft)
	}
	desktop.session.lastWords = "另一句话"
	if desktop.StageLiveScreenDraft() == nil || desktop.GetLiveScreenDraft() != draft {
		t.Fatal("overwrote pending draft")
	}
	if desktop.DismissLiveScreenDraft("stale") || !desktop.DismissLiveScreenDraft(draft.ID) {
		t.Fatal("draft matching failed")
	}
}
