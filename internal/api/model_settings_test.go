package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
)

func TestModelSettingsRequireHostLocalAndJSON(t *testing.T) {
	models, err := modelsettings.Open(t.TempDir(), keychain.New("com.cnkore.linyan.model-settings-test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{mux: http.NewServeMux()}
	srv.SetModelSettings(models)
	for _, tc := range []struct {
		name, path, addr, origin, contentType, body string
		want                                        int
	}{
		{"paired remote cannot access settings", "/api/settings/models", "192.0.2.10:3000", "", "application/json", `{}`, http.StatusForbidden},
		{"foreign origin cannot reach loopback", "/api/settings/models", "127.0.0.1:3000", "http://localhost.evil.invalid", "application/json", `{}`, http.StatusForbidden},
		{"text body cannot change settings", "/api/settings/models", "127.0.0.1:3000", "", "text/plain", `{"mode":"offline"}`, http.StatusUnsupportedMediaType},
		{"malformed settings have generic error", "/api/settings/models", "127.0.0.1:3000", "", "application/json", `{"external":{"api_key":"fixture-only-key"}}{`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:41930"+tc.path, strings.NewReader(tc.body))
			r.RemoteAddr = tc.addr
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Content-Type", tc.contentType)
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, r)
			if w.Code != tc.want || strings.Contains(w.Body.String(), "fixture-only-key") {
				t.Fatalf("got status %d and body %s, expected status %d", w.Code, w.Body, tc.want)
			}
		})
	}
}
