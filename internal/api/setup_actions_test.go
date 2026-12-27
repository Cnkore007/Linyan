package api

import (
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
	"net/http"
	"strings"
	"testing"
)

func TestSetupRequiresExplicitAction(t *testing.T) {
	srv, ts, _ := newTestServer(t)
	models, err := modelsettings.Open(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetModelSettings(models)
	for _, tc := range []struct {
		origin, body string
		status       int
	}{
		{"", `{"local":{"model":"qwen3:1.7b"},"download":true}`, 400},
		{"https://example.org", `{"test_and_enable":true,"download":true}`, 403},
	} {
		req, _ := http.NewRequest("POST", ts.URL+"/api/device/setup", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", tc.origin)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("unexpected status %v", response.StatusCode)
		}
	}
	if mode, _ := models.LocalSnapshot(); mode != modelsettings.ModeOffline {
		t.Fatal("unexpected mode change")
	}
}

func TestForegroundSetupCheck(t *testing.T) {
	g := governor.New(governor.DefaultConfig())
	g.UpdateSignals(governor.Signals{Activities: []governor.Activity{governor.ActivityActiveWork}, OnACPower: true, FreeMemMiB: 8192})
	if !allowSetupCheck(g.Status()) {
		t.Fatal("foreground action blocked")
	}
	g.SetManualMode(governor.ManualPause30m)
	if allowSetupCheck(g.Status()) {
		t.Fatal("manual pause ignored")
	}
	g.SetManualMode(governor.ManualNone)
	g.UpdateSignals(governor.Signals{Activities: []governor.Activity{governor.ActivityMusic}, OnACPower: true, FreeMemMiB: 8192})
	if allowSetupCheck(g.Status()) {
		t.Fatal("media protection ignored")
	}
}
