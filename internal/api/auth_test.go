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
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestIsLoopbackAddr(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:41930", "localhost:41930", "[::1]:41930"} {
		if !IsLoopbackAddr(ok) {
			t.Fatalf("expected loopback for %s", ok)
		}
	}
	for _, bad := range []string{"0.0.0.0:41930", "192.168.1.10:41930", ":41930"} {
		if IsLoopbackAddr(bad) {
			t.Fatalf("expected non-loopback for %s", bad)
		}
	}
}

func TestRemotePairingAuthAndRevocation(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mem := memory.New(st)
	ranker := learning.New(st)
	sk := skills.NewRegistry(st, ranker)
	_ = sk.SeedBuiltins(context.Background())
	sec := sect.NewLedger(st)
	gov := governor.New(governor.DefaultConfig())
	router := routing.NewRouter(gov, ranker, runtime.NewLocalDeterministicAdapter("local-deterministic"))
	sched := scheduler.New(st, mem, sk, ranker, sec, gov, router)

	srv := NewServer(st, mem, sk, ranker, sec, gov, sched, t.TempDir(), "")
	srv.SetAuthConfig(AuthConfig{AllowRemote: true, PairingCode: "pair-once-99"})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unauthenticated request to protected endpoint must return 401.
	resp, err := http.Get(ts.URL + "/api/overview")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Health stays reachable.
	resp, err = http.Get(ts.URL + "/api/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected health 200, got %v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Wrong pairing code rejected.
	pBad, _ := json.Marshal(map[string]string{"pairing_code": "wrong", "name": "laptop"})
	resp, _ = http.Post(ts.URL+"/api/devices/pair", "application/json", bytes.NewReader(pBad))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad pairing code, got %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// Valid pairing issues bearer token.
	pGood, _ := json.Marshal(map[string]string{"pairing_code": "pair-once-99", "name": "my-mac"})
	resp, err = http.Post(ts.URL+"/api/devices/pair", "application/json", bytes.NewReader(pGood))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on pairing, got %v err=%v", resp, err)
	}
	var paired struct {
		Device store.PairedDevice `json:"device"`
		Token  string             `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&paired)
	_ = resp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// Revoking device immediately invalidates token.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/devices/"+paired.Device.ID, nil)
	delReq.Header.Set("Authorization", "Bearer "+paired.Token)
	resp, _ = http.DefaultClient.Do(delReq)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 revoking device, got %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	req2, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	req2.Header.Set("Authorization", "Bearer "+paired.Token)
	resp, _ = http.DefaultClient.Do(req2)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revocation, got %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestDesktopAuthRequiresLoopbackBearer(t *testing.T) {
	srv := &Server{}
	srv.SetAuthConfig(AuthConfig{DesktopToken: "test-desktop-token"})
	handler := srv.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	cases := []struct {
		name, path, addr, bearer string
		status                   int
		authenticated            bool
	}{
		{"missing", "/api/governor", "127.0.0.1:8000", "", http.StatusUnauthorized, false},
		{"invalid", "/api/governor", "127.0.0.1:8000", "Bearer wrong", http.StatusUnauthorized, false},
		{"remote", "/api/governor", "192.0.2.1:8000", "Bearer test-desktop-token", http.StatusUnauthorized, false},
		{"valid IPv6", "/api/governor", "[::1]:8000", "Bearer test-desktop-token", http.StatusOK, true},
		{"health", "/api/health", "127.0.0.1:8000", "", http.StatusOK, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.RemoteAddr = tc.addr
			req.Header.Set("Authorization", tc.bearer)
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, req)
			if got := resp.Code; got != tc.status {
				t.Fatalf("status = %d, want %d", got, tc.status)
			}
			if got := resp.Header().Get("X-Linyan-Desktop-Authenticated") == "1"; got != tc.authenticated {
				t.Fatalf("desktop auth marker presence = %t, want %t", got, tc.authenticated)
			}
		})
	}
}
