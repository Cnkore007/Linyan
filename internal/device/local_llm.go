package device

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	RuntimeOllama   = "ollama"
	RuntimeLlamaCpp = "llama.cpp"
	RuntimeMLX      = "mlx"

	RuntimeStatusAvailable        = "available"
	RuntimeStatusUnavailable      = "unavailable"
	RuntimeStatusRejectedNonLocal = "rejected_non_local"
	RuntimeStatusFailed           = "failed"

	defaultLocalLLMTimeout = 5 * time.Second
	maxLocalResponseBytes  = 1 << 20 // 1 MiB safety cap
	syntheticBenchPrompt   = "请用一句话概括：这是本地短测试，不涉及任何私有文档。"
)

var errRedirectBlocked = errors.New("redirects are blocked for local inference probes")

// LocalRuntimeConfig configures an optional loopback local inference probe or short-bench.
type LocalRuntimeConfig struct {
	Runtime    string        `json:"runtime"` // "ollama", "llama.cpp", "mlx"
	Endpoint   string        `json:"endpoint"`
	Model      string        `json:"model,omitempty"`
	Timeout    time.Duration `json:"timeout,omitempty"`
	HTTPClient *http.Client  `json:"-"`
}

// LocalRuntimeProbe captures the result of probing a local runtime endpoint.
type LocalRuntimeProbe struct {
	Runtime          string    `json:"runtime"`
	Endpoint         string    `json:"endpoint"`
	Status           string    `json:"status"` // available, unavailable, rejected_non_local, failed
	Model            string    `json:"model,omitempty"`
	ModelSHA256      string    `json:"model_sha256,omitempty"`
	AvailableModels  []string  `json:"available_models,omitempty"`
	LatencyMs        int64     `json:"latency_ms"`
	LocalityVerified bool      `json:"locality_verified"`
	Reason           string    `json:"reason,omitempty"`
	ProbedAt         time.Time `json:"probed_at"`
}

// LocalLLMBenchResult captures a zero-private-data synthetic short-bench result.
type LocalLLMBenchResult struct {
	Runtime          string    `json:"runtime"`
	Endpoint         string    `json:"endpoint"`
	Status           string    `json:"status"` // available, unavailable, rejected_non_local, failed
	Model            string    `json:"model,omitempty"`
	LatencyMs        int64     `json:"latency_ms"`
	LocalityVerified bool      `json:"locality_verified"`
	ResponsePreview  string    `json:"response_preview,omitempty"`
	Reason           string    `json:"reason,omitempty"`
	RecordedAt       time.Time `json:"recorded_at"`
}

func normalizeRuntimeConfig(cfg LocalRuntimeConfig) (LocalRuntimeConfig, error) {
	cfg.Runtime = strings.ToLower(strings.TrimSpace(cfg.Runtime))
	if cfg.Runtime == "" {
		cfg.Runtime = RuntimeOllama
	}
	switch cfg.Runtime {
	case RuntimeOllama:
		if strings.TrimSpace(cfg.Endpoint) == "" {
			cfg.Endpoint = "http://127.0.0.1:11434"
		}
	case RuntimeLlamaCpp, RuntimeMLX:
		if strings.TrimSpace(cfg.Endpoint) == "" {
			cfg.Endpoint = "http://127.0.0.1:8080"
		}
	default:
		return cfg, fmt.Errorf("unsupported local runtime %q", cfg.Runtime)
	}
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if cfg.Runtime != RuntimeOllama {
		cfg.Endpoint = strings.TrimSuffix(cfg.Endpoint, "/v1")
	}
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultLocalLLMTimeout
	}
	return cfg, nil
}

func isLoopbackEndpoint(rawURL string) (bool, string) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false, "invalid endpoint URL"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false, "endpoint scheme must be http or https"
	}
	if u.User != nil {
		return false, "endpoint must not contain embedded credentials"
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(rawURL, "#") {
		return false, "endpoint must not contain a query or fragment"
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false, "endpoint host is empty"
	}
	if host == "localhost" {
		return true, ""
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false, "non-loopback hostname rejected"
	}
	if !ip.IsLoopback() {
		return false, "non-loopback IP address rejected"
	}
	return true, ""
}

func isCloudOrProxiedModel(model string) (bool, string) {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false, ""
	}
	markers := []string{
		":cloud",
		"-cloud",
		"/cloud",
		"cloud:",
		"remote:",
		"proxy:",
		"http://",
		"https://",
		"openrouter/",
		"openai/",
		"anthropic/",
		"azure/",
	}
	for _, marker := range markers {
		if strings.Contains(m, marker) {
			return true, fmt.Sprintf("model %q rejected due to cloud/proxy marker %q", model, marker)
		}
	}
	return false, ""
}

var localRuntimeTransport = &http.Transport{
	DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		dialer := net.Dialer{Timeout: 5 * time.Second}
		if strings.EqualFold(host, "localhost") {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
			if err == nil {
				return conn, nil
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort("::1", port))
		}
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return nil, errors.New("non-loopback runtime connection rejected")
		}
		return dialer.DialContext(ctx, network, address)
	},
	IdleConnTimeout:     30 * time.Second,
	TLSHandshakeTimeout: 5 * time.Second,
}

func safeLocalHTTPClient(cfg LocalRuntimeConfig) *http.Client {
	c := http.Client{Transport: localRuntimeTransport}
	if cfg.HTTPClient != nil {
		c = *cfg.HTTPClient
		if c.Transport == nil {
			c.Transport = localRuntimeTransport
		}
	}
	c.Timeout = cfg.Timeout
	c.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return errRedirectBlocked
	}
	return &c
}

func isUnavailableErr(err error) bool {
	if err == nil {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if errors.Is(urlErr.Err, errRedirectBlocked) {
			return false
		}
		if errors.Is(urlErr.Err, context.DeadlineExceeded) || errors.Is(urlErr.Err, context.Canceled) {
			return false
		}
		if strings.Contains(strings.ToLower(urlErr.Error()), "connection refused") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(err.Error()), "connection refused")
}

// ProbeLocalRuntime checks whether a loopback local inference server is reachable
// and exposes at least one verified non-cloud model. No private docs are read or written.
func ProbeLocalRuntime(ctx context.Context, cfg LocalRuntimeConfig) LocalRuntimeProbe {
	now := time.Now().UTC()
	norm, err := normalizeRuntimeConfig(cfg)
	if err != nil {
		return LocalRuntimeProbe{
			Runtime:          strings.TrimSpace(cfg.Runtime),
			Endpoint:         strings.TrimSpace(cfg.Endpoint),
			Status:           RuntimeStatusFailed,
			LocalityVerified: false,
			Reason:           err.Error(),
			ProbedAt:         now,
		}
	}

	probe := LocalRuntimeProbe{
		Runtime:  norm.Runtime,
		Endpoint: norm.Endpoint,
		ProbedAt: now,
	}

	if ok, reason := isLoopbackEndpoint(norm.Endpoint); !ok {
		probe.Status = RuntimeStatusRejectedNonLocal
		probe.LocalityVerified = false
		probe.Reason = reason
		return probe
	}

	if norm.Model != "" {
		if blocked, reason := isCloudOrProxiedModel(norm.Model); blocked {
			probe.Status = RuntimeStatusRejectedNonLocal
			probe.Model = norm.Model
			probe.LocalityVerified = false
			probe.Reason = reason
			return probe
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, norm.Timeout)
	defer cancel()

	modelsPath := "/v1/models"
	if norm.Runtime == RuntimeOllama {
		modelsPath = "/api/tags"
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, norm.Endpoint+modelsPath, nil)
	if err != nil {
		probe.Status = RuntimeStatusFailed
		probe.Reason = err.Error()
		return probe
	}

	client := safeLocalHTTPClient(norm)
	start := time.Now()
	resp, err := client.Do(req)
	probe.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		if errors.Is(err, errRedirectBlocked) {
			probe.Status = RuntimeStatusRejectedNonLocal
			probe.LocalityVerified = false
			probe.Reason = "endpoint attempted HTTP redirect; locality cannot be verified"
			return probe
		}
		if isUnavailableErr(err) {
			probe.Status = RuntimeStatusUnavailable
			probe.Reason = "local runtime endpoint unreachable"
			return probe
		}
		probe.Status = RuntimeStatusFailed
		probe.Reason = err.Error()
		return probe
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		probe.Status = RuntimeStatusRejectedNonLocal
		probe.LocalityVerified = false
		probe.Reason = "endpoint returned redirect; locality cannot be verified"
		return probe
	}
	if resp.StatusCode != http.StatusOK {
		probe.Status = RuntimeStatusFailed
		probe.Reason = fmt.Sprintf("unexpected HTTP status %d", resp.StatusCode)
		return probe
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalResponseBytes))
	if err != nil {
		probe.Status = RuntimeStatusFailed
		probe.Reason = err.Error()
		return probe
	}

	discovered, err := parseModelList(norm.Runtime, body)
	if err != nil {
		probe.Status = RuntimeStatusFailed
		probe.Reason = err.Error()
		return probe
	}

	// A non-nil list distinguishes a successful, possibly empty listing from a failed probe.
	localModels := make([]string, 0, len(discovered))
	skippedCloud := 0
	for _, m := range discovered {
		if blocked, _ := isCloudOrProxiedModel(m); blocked {
			skippedCloud++
			continue
		}
		localModels = append(localModels, m)
	}
	probe.AvailableModels = localModels

	if norm.Model != "" {
		probe.Model = norm.Model
		for _, model := range localModels {
			if model == norm.Model || (norm.Runtime == RuntimeOllama && model == norm.Model+":latest") {
				probe.Model = model
				if norm.Runtime == RuntimeOllama {
					probe.ModelSHA256 = ollamaModelDigest(body, model)
				}
				probe.Status = RuntimeStatusAvailable
				probe.LocalityVerified = true
				return probe
			}
		}
		probe.Status = RuntimeStatusUnavailable
		probe.Reason = "configured model not found among the local runtime's available models"
		return probe
	}

	if len(localModels) > 0 {
		probe.Model = localModels[0]
		probe.Status = RuntimeStatusAvailable
		probe.LocalityVerified = true
		if skippedCloud > 0 {
			probe.Reason = fmt.Sprintf("skipped %d cloud/proxied model(s)", skippedCloud)
		}
		return probe
	}

	if skippedCloud > 0 {
		probe.Status = RuntimeStatusRejectedNonLocal
		probe.LocalityVerified = false
		probe.Reason = "all discovered models appear to be cloud/proxied"
		return probe
	}

	probe.Status = RuntimeStatusUnavailable
	probe.LocalityVerified = true
	probe.Reason = "local runtime reachable but no models loaded"
	return probe
}

type ollamaModelListing struct {
	Models []struct {
		Name        string `json:"name"`
		Model       string `json:"model"`
		Digest      string `json:"digest"`
		RemoteModel string `json:"remote_model"`
		RemoteHost  string `json:"remote_host"`
	} `json:"models"`
}

func ollamaModelDigest(body []byte, selected string) string {
	var payload ollamaModelListing
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	for _, model := range payload.Models {
		name := strings.TrimSpace(model.Name)
		if name == "" {
			name = strings.TrimSpace(model.Model)
		}
		if name != selected || model.RemoteModel != "" || model.RemoteHost != "" {
			continue
		}
		digest := strings.TrimPrefix(strings.ToLower(model.Digest), "sha256:")
		if _, err := hex.DecodeString(digest); err == nil && len(digest) == 64 {
			return digest
		}
	}
	return ""
}

func parseModelList(runtimeKind string, body []byte) ([]string, error) {
	if runtimeKind == RuntimeOllama {
		var payload ollamaModelListing
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, fmt.Errorf("invalid ollama tags payload: %w", err)
		}
		if payload.Models == nil {
			return nil, errors.New("missing ollama models array")
		}
		out := make([]string, 0, len(payload.Models))
		for _, m := range payload.Models {
			if m.RemoteModel != "" || m.RemoteHost != "" {
				continue
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = strings.TrimSpace(m.Model)
			}
			if name != "" {
				out = append(out, name)
			}
		}
		return out, nil
	}

	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("invalid openai-compatible models payload: %w", err)
	}
	if payload.Data == nil {
		return nil, errors.New("missing models data array")
	}
	out := make([]string, 0, len(payload.Data))
	for _, m := range payload.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			out = append(out, id)
		}
	}
	return out, nil
}

// RunLocalLLMShortBench runs a tiny synthetic Chinese prompt against a verified
// loopback local inference server. It enforces strict locality checks BEFORE
// sending any prompt, reads zero private documents, and writes zero files.
func RunLocalLLMShortBench(ctx context.Context, cfg LocalRuntimeConfig) LocalLLMBenchResult {
	now := time.Now().UTC()
	norm, err := normalizeRuntimeConfig(cfg)
	if err != nil {
		return LocalLLMBenchResult{
			Runtime:          strings.TrimSpace(cfg.Runtime),
			Endpoint:         strings.TrimSpace(cfg.Endpoint),
			Status:           RuntimeStatusFailed,
			LocalityVerified: false,
			Reason:           err.Error(),
			RecordedAt:       now,
		}
	}

	res := LocalLLMBenchResult{
		Runtime:    norm.Runtime,
		Endpoint:   norm.Endpoint,
		Model:      norm.Model,
		RecordedAt: now,
	}

	if ok, reason := isLoopbackEndpoint(norm.Endpoint); !ok {
		res.Status = RuntimeStatusRejectedNonLocal
		res.LocalityVerified = false
		res.Reason = reason
		return res
	}

	if norm.Model != "" {
		if blocked, reason := isCloudOrProxiedModel(norm.Model); blocked {
			res.Status = RuntimeStatusRejectedNonLocal
			res.LocalityVerified = false
			res.Reason = reason
			return res
		}
	} else {
		probe := ProbeLocalRuntime(ctx, norm)
		if probe.Status != RuntimeStatusAvailable || !probe.LocalityVerified || probe.Model == "" {
			res.Status = probe.Status
			res.Model = probe.Model
			res.LatencyMs = probe.LatencyMs
			res.LocalityVerified = false
			res.Reason = probe.Reason
			return res
		}
		norm.Model = probe.Model
		res.Model = probe.Model
	}

	// Defense-in-depth re-check immediately prior to dispatching the synthetic prompt.
	if blocked, reason := isCloudOrProxiedModel(norm.Model); blocked {
		res.Status = RuntimeStatusRejectedNonLocal
		res.LocalityVerified = false
		res.Reason = reason
		return res
	}

	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, norm.Timeout)
	defer cancel()

	var (
		benchPath string
		reqBytes  []byte
	)
	if norm.Runtime == RuntimeOllama {
		benchPath = "/api/generate"
		reqBytes, err = json.Marshal(map[string]any{
			"model":  norm.Model,
			"prompt": syntheticBenchPrompt,
			"stream": false,
			"options": map[string]any{
				"num_predict": 32,
			},
		})
	} else {
		benchPath = "/v1/chat/completions"
		reqBytes, err = json.Marshal(map[string]any{
			"model": norm.Model,
			"messages": []map[string]string{
				{"role": "user", "content": syntheticBenchPrompt},
			},
			"max_tokens": 32,
			"stream":     false,
		})
	}
	if err != nil {
		res.Status = RuntimeStatusFailed
		res.Reason = err.Error()
		return res
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, norm.Endpoint+benchPath, bytes.NewReader(reqBytes))
	if err != nil {
		res.Status = RuntimeStatusFailed
		res.Reason = err.Error()
		return res
	}
	req.Header.Set("Content-Type", "application/json")

	client := safeLocalHTTPClient(norm)
	start := time.Now()
	resp, err := client.Do(req)
	res.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		if errors.Is(err, errRedirectBlocked) {
			res.Status = RuntimeStatusRejectedNonLocal
			res.LocalityVerified = false
			res.Reason = "endpoint attempted HTTP redirect; prompt not forwarded"
			return res
		}
		if isUnavailableErr(err) {
			res.Status = RuntimeStatusUnavailable
			res.Reason = "local runtime endpoint unreachable"
			return res
		}
		res.Status = RuntimeStatusFailed
		res.Reason = err.Error()
		return res
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		res.Status = RuntimeStatusRejectedNonLocal
		res.LocalityVerified = false
		res.Reason = "endpoint returned redirect; locality cannot be verified"
		return res
	}
	if resp.StatusCode != http.StatusOK {
		res.Status = RuntimeStatusFailed
		res.Reason = fmt.Sprintf("unexpected HTTP status %d", resp.StatusCode)
		return res
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalResponseBytes))
	if err != nil {
		res.Status = RuntimeStatusFailed
		res.Reason = err.Error()
		return res
	}

	preview, err := parseBenchResponse(norm.Runtime, body)
	if err != nil {
		res.Status = RuntimeStatusFailed
		res.Reason = err.Error()
		return res
	}

	res.Status = RuntimeStatusAvailable
	res.LocalityVerified = true
	res.ResponsePreview = truncateRunes(preview, 120)
	res.RecordedAt = time.Now().UTC()
	return res
}

func parseBenchResponse(runtimeKind string, body []byte) (string, error) {
	if runtimeKind == RuntimeOllama {
		var payload struct {
			Response string `json:"response"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return "", fmt.Errorf("invalid ollama generate payload: %w", err)
		}
		return strings.TrimSpace(payload.Response), nil
	}
	var payload struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("invalid chat completions payload: %w", err)
	}
	if len(payload.Choices) == 0 {
		return "", errors.New("chat completions payload missing choices")
	}
	return strings.TrimSpace(payload.Choices[0].Message.Content), nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
