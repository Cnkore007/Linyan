package device

import (
	"context"
	"net/http"
	"time"
)

type Connectivity struct {
	GitHub bool `json:"github"`
	Ollama bool `json:"ollama"`
}

// CheckConnectivity uses the daemon's normal network route. No caller-supplied
// addresses, credentials, cookies, device profile or model data are sent.
func CheckConnectivity(ctx context.Context) Connectivity {
	return checkConnectivity(ctx, http.DefaultTransport)
}

func checkConnectivity(ctx context.Context, transport http.RoundTripper) Connectivity {
	ctx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	probe := func(url string) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
		if err != nil {
			return false
		}
		req.Header.Set("Cache-Control", "no-cache")
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode >= 200 && resp.StatusCode < 300
	}
	github := make(chan bool, 1)
	go func() { github <- probe("https://github.com/") }()
	registry := probe("https://registry.ollama.ai/v2/library/qwen3/manifests/1.7b")
	return Connectivity{GitHub: <-github, Ollama: registry}
}
