package device

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ValidateLocalRuntime normalizes settings without contacting the endpoint.
func ValidateLocalRuntime(cfg LocalRuntimeConfig) (LocalRuntimeConfig, error) {
	cfg, err := normalizeRuntimeConfig(cfg)
	if err != nil {
		return cfg, err
	}
	if ok, reason := isLoopbackEndpoint(cfg.Endpoint); !ok {
		return cfg, errors.New(reason)
	}
	if blocked, reason := isCloudOrProxiedModel(cfg.Model); blocked {
		return cfg, errors.New(reason)
	}
	return cfg, nil
}

// GenerateLocal verifies the model is listed before sending the user prompt.
func GenerateLocal(ctx context.Context, cfg LocalRuntimeConfig, prompt string) (string, error) {
	cfg, err := ValidateLocalRuntime(cfg)
	if err != nil {
		return "", err
	}
	probe := ProbeLocalRuntime(ctx, cfg)
	if probe.Status != RuntimeStatusAvailable || !probe.LocalityVerified {
		return "", fmt.Errorf("local model unavailable: %s", probe.Reason)
	}

	path := "/v1/chat/completions"
	payload := map[string]any{
		"model": probe.Model, "stream": false, "max_tokens": 1024,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
	}
	if cfg.Runtime == RuntimeOllama {
		path = "/api/generate"
		payload = map[string]any{
			"model": probe.Model, "stream": false, "prompt": prompt,
			"options": map[string]int{"num_predict": 1024},
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint+path, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := safeLocalHTTPClient(cfg).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("local model returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalResponseBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxLocalResponseBytes {
		return "", errors.New("local model response exceeds limit")
	}
	text, err := parseBenchResponse(cfg.Runtime, data)
	if err == nil && text == "" {
		err = errors.New("local model returned an empty response")
	}
	return text, err
}
