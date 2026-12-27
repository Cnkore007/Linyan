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
	text, unfinished, err := generateLocal(ctx, cfg, prompt)
	if err == nil && unfinished != "" {
		err = errors.New(unfinished)
	}
	return text, err
}

func generateLocal(ctx context.Context, cfg LocalRuntimeConfig, prompt string) (text, unfinished string, err error) {
	cfg, err = ValidateLocalRuntime(cfg)
	if err != nil {
		return "", "", err
	}
	probeConfig := cfg
	probeConfig.Timeout = min(cfg.Timeout, defaultLocalLLMTimeout)
	probe := ProbeLocalRuntime(ctx, probeConfig)
	if probe.Status != RuntimeStatusAvailable || !probe.LocalityVerified {
		return "", "", fmt.Errorf("local model unavailable: %s", probe.Reason)
	}

	path := "/v1/chat/completions"
	payload := map[string]any{
		"model": probe.Model, "stream": false,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
	}
	if cfg.Runtime == RuntimeOllama {
		path = "/api/generate"
		payload = map[string]any{
			"model": probe.Model, "stream": false, "prompt": prompt,
			"options": map[string]int{"num_predict": -1},
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint+path, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := safeLocalHTTPClient(cfg).Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("local model returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalResponseBytes+1))
	if err != nil {
		return "", "", err
	}
	if len(data) > maxLocalResponseBytes {
		return "", "", errors.New("local model response exceeds limit")
	}
	return parseLocalGeneration(cfg.Runtime, data)
}

func parseLocalGeneration(runtimeKind string, data []byte) (text, unfinished string, err error) {
	var response struct {
		Error      string `json:"error"`
		Response   string `json:"response"`
		Done       bool   `json:"done"`
		DoneReason string `json:"done_reason"`
		Choices    []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return "", "", err
	}
	if response.Error != "" {
		return "", "", errors.New("本机模型报告生成失败")
	}
	var reason string
	if runtimeKind == RuntimeOllama {
		text = response.Response
		if response.Done {
			reason = response.DoneReason
			if reason == "" { // Older Ollama responses only report done.
				reason = "stop"
			}
		}
	} else if len(response.Choices) > 0 {
		text = response.Choices[0].Message.Content
		reason = response.Choices[0].FinishReason
	}
	if text == "" {
		return "", "", errors.New("本机模型未返回正文")
	}
	switch reason {
	case "stop":
		return text, "", nil
	case "length":
		return text, "本机模型达到生成长度或上下文上限，草稿可能不完整", nil
	default:
		return text, "本机模型未确认生成正常结束，请检查草稿完整性", nil
	}
}
