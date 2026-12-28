package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestEvolutionWaitingRequiresDedicatedLocalRoute(t *testing.T) {
	srv, _, db := newTestServer(t)
	srv.SetAuthConfig(AuthConfig{AllowRemote: true, DesktopToken: "local-token"})
	ctx := context.Background()
	if err := db.UpsertPairedDevice(ctx, store.PairedDevice{ID: "remote", TokenHash: hashToken("remote-token")}); err != nil {
		t.Fatal(err)
	}
	const itemID = "evolution-fixture"
	if err := db.UpsertWaitingItem(ctx, core.WaitingItem{ID: itemID, Kind: eval.ReplayWaitingKind, Scope: "project:fixture"}); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		name, method, path, body string
		local, visible           bool
		status                   int
	}{
		{"local list", http.MethodGet, "/api/waiting", "", true, true, http.StatusOK},
		{"paired list", http.MethodGet, "/api/waiting", "", false, false, http.StatusOK},
		{"paired replay read", http.MethodGet, "/api/evolution?project_id=fixture", "", false, false, http.StatusForbidden},
		{"paired generic resolve", http.MethodPost, "/api/waiting/" + itemID + "/resolve", `{"promote":true}`, false, false, http.StatusForbidden},
		{"local generic resolve", http.MethodPost, "/api/waiting/" + itemID + "/resolve", `{"promote":true}`, true, false, http.StatusConflict},
		{"trial without consent", http.MethodPost, "/api/evolution/replays/fixture/trial", `{"project_id":"fixture"}`, true, false, http.StatusForbidden},
	} {
		t.Run(check.name, func(t *testing.T) {
			req := httptest.NewRequest(check.method, "http://127.0.0.1:41930"+check.path, strings.NewReader(check.body))
			req.RemoteAddr = "192.0.2.10:40000"
			token := "remote-token"
			if check.local {
				req.RemoteAddr = "127.0.0.1:40000"
				token = "local-token"
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			srv.Handler().ServeHTTP(res, req)
			if res.Code != check.status || strings.Contains(res.Body.String(), itemID) != check.visible {
				t.Fatalf("status %d, body %s", res.Code, res.Body.String())
			}
		})
	}
	item, err := db.GetWaitingItem(ctx, itemID)
	if err != nil || item == nil || item.Resolved {
		t.Fatalf("trial waiting was changed by a denied request: %+v, %v", item, err)
	}
}
