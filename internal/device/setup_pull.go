package device

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const StarterModel = "qwen3:1.7b"
const StarterEndpoint = "http://127.0.0.1:11434"

// PullStarter requests only the fixed model from a confirmed local Ollama service.
func PullStarter(ctx context.Context) error {
	body, err := json.Marshal(map[string]any{"model": StarterModel, "stream": false})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, StarterEndpoint+"/api/pull", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := safeLocalHTTPClient(LocalRuntimeConfig{Timeout: 30 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var result struct {
		Status string
		Error  string
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&result) != nil || result.Status != "success" || result.Error != "" {
		return errors.New("model download failed")
	}
	return nil
}
