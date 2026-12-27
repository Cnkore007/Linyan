package device

import (
	"context"
	"net/http"
	"testing"
)

type checkTransport func(*http.Request) (*http.Response, error)

func (f checkTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestConnectivity(t *testing.T) {
	for _, tc := range []struct {
		github, registry int
		want             Connectivity
	}{{200, 403, Connectivity{GitHub: true}}, {302, 200, Connectivity{Ollama: true}}, {0, 0, Connectivity{}}, {200, 200, Connectivity{true, true}}} {
		got := checkConnectivity(t.Context(), checkTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != "HEAD" || r.URL.Scheme != "https" || r.Body != nil || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("unexpected request")
			}
			status := tc.github
			switch r.URL.Host {
			case "github.com":
			case "registry.ollama.ai":
				status = tc.registry
			default:
				t.Errorf("unexpected target %s", r.URL.Host)
			}
			if status == 0 {
				return nil, context.DeadlineExceeded
			}
			return &http.Response{StatusCode: status, Body: http.NoBody, Header: http.Header{"Location": {"https://example.org/"}}}, nil
		}))
		if got != tc.want {
			t.Errorf("got %+v want %+v", got, tc.want)
		}
	}
}
