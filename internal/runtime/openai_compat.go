package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

var (
	ErrUnverifiedLocality = errors.New("runtime: endpoint cannot prove local-only execution (e.g. cloud proxy model)")
	ErrUploadNotPermitted = errors.New("runtime: remote inference requires explicit upload permission")
	ErrPaidNotPermitted   = errors.New("runtime: paid endpoint requires explicit paid permission and budget")
)

// OpenAICompatConfig configures an optional user-provided Ollama/llama.cpp/cloud endpoint.
type OpenAICompatConfig struct {
	ID               string
	Endpoint         string
	Model            string
	APIKey           string
	ClaimedLocal     bool
	CloudProxyModel  bool // e.g. Ollama local URL routing to a cloud model
	CostPerCallCents int64
	Timeout          time.Duration
}

// OpenAICompatibleAdapter connects to an optional OpenAI-compatible HTTP endpoint
// while strictly refusing unverified cloud proxies for local-only tasks.
type OpenAICompatibleAdapter struct {
	cfg    OpenAICompatConfig
	client *http.Client
}

func NewOpenAICompatibleAdapter(cfg OpenAICompatConfig) *OpenAICompatibleAdapter {
	to := cfg.Timeout
	if to <= 0 {
		to = 30 * time.Second
	}
	return &OpenAICompatibleAdapter{
		cfg:    cfg,
		client: &http.Client{Timeout: to},
	}
}

func (a *OpenAICompatibleAdapter) ID() string      { return a.cfg.ID }
func (a *OpenAICompatibleAdapter) Version() string { return "1.0.0" }

func (a *OpenAICompatibleAdapter) isLoopbackEndpoint() bool {
	u, err := url.Parse(a.cfg.Endpoint)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (a *OpenAICompatibleAdapter) Locality() string {
	if a.LocalityVerified() {
		return "local"
	}
	return "authorized_cloud"
}

// LocalityVerified returns true ONLY when the endpoint is loopback AND does not
// proxy to a cloud model (e.g. Ollama cloud tags).
func (a *OpenAICompatibleAdapter) LocalityVerified() bool {
	if !a.cfg.ClaimedLocal || a.cfg.CloudProxyModel {
		return false
	}
	if strings.Contains(strings.ToLower(a.cfg.Model), ":cloud") || strings.Contains(strings.ToLower(a.cfg.Model), "-cloud") {
		return false
	}
	return a.isLoopbackEndpoint()
}

func (a *OpenAICompatibleAdapter) Deterministic() bool { return false }
func (a *OpenAICompatibleAdapter) EstimatedMemMiB() int {
	if a.LocalityVerified() {
		return 2048
	}
	return 64
}
func (a *OpenAICompatibleAdapter) EstimatedCostCents(_ core.CapabilityRequest) int64 {
	return a.cfg.CostPerCallCents
}
func (a *OpenAICompatibleAdapter) IsolationCaps() IsolationCaps {
	return IsolationCaps{
		CleanSession:        true,
		ReadOnlyWorkspace:   false,
		ControlledNetwork:   false,
		ControlledTools:     false,
		IsolatedCredentials: false,
	}
}
func (a *OpenAICompatibleAdapter) SupportsOperation(op string) bool {
	return op == "draft_explanation" || op == "weekly_report" || op == "general"
}

func (a *OpenAICompatibleAdapter) Execute(ctx context.Context, req core.CapabilityRequest, _ core.ContextGrant) (core.ExecutionReceipt, error) {
	isLocal := a.LocalityVerified()
	if req.LocalOnly && !isLocal {
		return core.ExecutionReceipt{}, ErrUnverifiedLocality
	}
	if !isLocal && !req.AllowUpload {
		return core.ExecutionReceipt{}, ErrUploadNotPermitted
	}
	if a.cfg.CostPerCallCents > 0 && (!req.AllowPaidCall || a.cfg.CostPerCallCents > req.BudgetCapCents) {
		return core.ExecutionReceipt{}, ErrPaidNotPermitted
	}

	payload := map[string]any{
		"model": a.cfg.Model,
		"messages": []map[string]string{
			{"role": "user", "content": fmt.Sprintf("Task: %s", req.Operation)},
		},
		"temperature": 0,
	}
	body, _ := json.Marshal(payload)
	urlStr := strings.TrimRight(a.cfg.Endpoint, "/") + "/v1/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(body))
	if err != nil {
		return core.ExecutionReceipt{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if a.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	}

	start := time.Now()
	resp, err := a.client.Do(httpReq)
	if err != nil {
		return core.ExecutionReceipt{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return core.ExecutionReceipt{}, fmt.Errorf("runtime: endpoint returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return core.ExecutionReceipt{}, err
	}
	text := ""
	if len(parsed.Choices) > 0 {
		text = parsed.Choices[0].Message.Content
	}
	return core.ExecutionReceipt{
		Status:          "completed",
		EngineID:        a.cfg.ID,
		ArtifactContent: text,
		CostCents:       a.cfg.CostPerCallCents,
		DurationMs:      time.Since(start).Milliseconds(),
	}, nil
}
