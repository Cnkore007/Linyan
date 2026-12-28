package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestModelComparisonRoutesRequireHostAndHistoricalSamples(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	models, err := modelsettings.Open(t.TempDir(), keychain.New("com.cnkore.linyan.comparison-test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	old := modelsettings.Local{Runtime: "ollama", Endpoint: "http://127.0.0.1:11434", Model: "old-model"}
	if _, err := models.Save(modelsettings.Update{Mode: modelsettings.ModeLocal, Local: old}); err != nil {
		t.Fatal(err)
	}
	srv := &Server{mux: http.NewServeMux(), store: db}
	srv.SetModelSettings(models)

	for _, test := range []struct {
		name, method, path, addr, body string
		want                           int
	}{
		{"sample list", "GET", "comparison-samples", "127.0.0.1:3000", "", http.StatusOK},
		{"remote sample list", "GET", "comparison-samples", "192.0.2.10:3000", "", http.StatusForbidden},
		{"unknown historical sample", "POST", "compare", "127.0.0.1:3000", `{"candidate":{"runtime":"ollama","model":"candidate-model"},"samples":[{"task_id":"missing","artifact_id":"missing","version":1}]}`, http.StatusBadRequest},
		{"network endpoint", "POST", "compare", "127.0.0.1:3000", `{"candidate":{"runtime":"ollama","endpoint":"https://example.invalid","model":"candidate-model"}}`, http.StatusBadRequest},
		{"unconfirmed activation", "POST", "activate", "127.0.0.1:3000", `{"comparison_id":"earlier"}`, http.StatusConflict},
		{"unknown comparison", "POST", "activate", "127.0.0.1:3000", `{"comparison_id":"earlier","confirmed":true}`, http.StatusConflict},
		{"unknown rollback", "POST", "rollback", "127.0.0.1:3000", `{"switch_id":"earlier"}`, http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "http://127.0.0.1:41930/api/settings/models/"+test.path, strings.NewReader(test.body))
			request.RemoteAddr = test.addr
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			srv.Handler().ServeHTTP(recorder, request)
			if recorder.Code != test.want {
				t.Fatalf("got status %d and body %s, expected status %d", recorder.Code, recorder.Body, test.want)
			}
			if test.want == http.StatusOK {
				var body struct {
					Samples []modelsettings.SampleOption `json:"samples"`
				}
				if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body.Samples == nil || len(body.Samples) != 0 {
					t.Fatalf("empty history must return an empty sample list, got %s", recorder.Body)
				}
			}
		})
	}
	if mode, local := models.LocalSnapshot(); mode != modelsettings.ModeLocal || local != old {
		t.Fatalf("rejected requests changed the active model: %s %+v", mode, local)
	}
}
