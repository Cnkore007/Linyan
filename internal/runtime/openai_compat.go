package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

var (
	ErrUnverifiedLocality  = errors.New("runtime: endpoint cannot prove local-only execution (e.g. cloud proxy model)")
	ErrUploadNotPermitted  = errors.New("runtime: remote inference requires explicit upload permission")
	ErrPaidNotPermitted    = errors.New("runtime: paid endpoint requires explicit paid permission and budget")
	ErrInferenceApproval   = errors.New("runtime: external inference requires explicit task approval")
	ErrInferenceCredential = errors.New("runtime: external API credential unavailable")
	ErrInferenceTransport  = errors.New("runtime: inference request failed")
)

// InferenceHTTPError reports the status without response contents or request details.
type InferenceHTTPError struct{ StatusCode int }

func (e *InferenceHTTPError) Error() string {
	return fmt.Sprintf("runtime: endpoint returned HTTP %d", e.StatusCode)
}

// OpenAICompatConfig configures an optional user-provided Ollama/llama.cpp/cloud endpoint.
type OpenAICompatConfig struct {
	ID               string
	Endpoint         string
	Model            string
	APIKey           string
	LookupAPIKey     func() (string, error)
	SettingsRevision string
	HTTPClient       *http.Client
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
	client := http.Client{}
	if cfg.HTTPClient != nil {
		client = *cfg.HTTPClient
	}
	client.Timeout = to
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &OpenAICompatibleAdapter{cfg: cfg, client: &client}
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
	if a.cfg.ID == ConfiguredExternalID || !a.cfg.ClaimedLocal || a.cfg.CloudProxyModel {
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
	if a.cfg.ID == ConfiguredExternalID {
		return op == string(core.TaskKindGeneral) || op == string(core.TaskKindWeeklyReport)
	}
	return op == "draft_explanation" || op == "weekly_report" || op == "general"
}

func (a *OpenAICompatibleAdapter) Execute(ctx context.Context, req core.CapabilityRequest, grant core.ContextGrant) (core.ExecutionReceipt, error) {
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

	prompt := fmt.Sprintf("Task: %s", req.Operation)
	endpoint := strings.TrimRight(a.cfg.Endpoint, "/")
	key := a.cfg.APIKey
	if a.cfg.ID == ConfiguredExternalID {
		if err := a.authorizeExternal(req, grant); err != nil {
			return core.ExecutionReceipt{}, err
		}
		var err error
		endpoint, err = ValidateExternalEndpoint(endpoint)
		if err != nil {
			return core.ExecutionReceipt{}, err
		}
		prompt, err = ConfiguredPrompt(req)
		if err != nil {
			return core.ExecutionReceipt{}, err
		}
		if a.cfg.LookupAPIKey == nil {
			return core.ExecutionReceipt{}, ErrInferenceCredential
		}
		key, err = a.cfg.LookupAPIKey()
		if err != nil || !ValidAPIKey(key) {
			return core.ExecutionReceipt{}, ErrInferenceCredential
		}
	} else if isLocal && req.Inputs["prompt"] != nil {
		var err error
		prompt, err = ConfiguredPrompt(req)
		if err != nil {
			return core.ExecutionReceipt{}, err
		}
	}
	payload := map[string]any{
		"model":       a.cfg.Model,
		"messages":    []map[string]string{{"role": "user", "content": prompt}},
		"temperature": 0,
		"stream":      false,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return core.ExecutionReceipt{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return core.ExecutionReceipt{}, errors.New("runtime: invalid inference request URL")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}

	start := time.Now()
	resp, err := a.client.Do(httpReq)
	if err != nil {
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
			return core.ExecutionReceipt{}, context.DeadlineExceeded
		}
		return core.ExecutionReceipt{}, ErrInferenceTransport
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return core.ExecutionReceipt{}, &InferenceHTTPError{StatusCode: resp.StatusCode}
	}

	var parsed struct {
		ID      string `json:"id"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	const maxResponseBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes || json.Unmarshal(data, &parsed) != nil {
		return core.ExecutionReceipt{}, errors.New("runtime: invalid inference response")
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		return core.ExecutionReceipt{}, errors.New("runtime: empty inference response")
	}
	text := parsed.Choices[0].Message.Content
	if key != "" {
		text = strings.ReplaceAll(text, key, "[redacted]")
	}
	receiptData := map[string]any{}
	if a.cfg.ID == ConfiguredExternalID && parsed.ID != "" && len(parsed.ID) <= 512 && (key == "" || !strings.Contains(parsed.ID, key)) {
		receiptData["provider_receipt_id"] = parsed.ID
	}
	status := "completed"
	observations := a.costObservations()
	switch parsed.Choices[0].FinishReason {
	case "", "stop", "eos":
	default:
		status = "incomplete"
		observations = append(observations, "模型提前结束，已保留部分草稿供检查。")
	}
	return core.ExecutionReceipt{
		Status:          status,
		EngineID:        a.cfg.ID,
		ArtifactContent: text,
		CostCents:       a.cfg.CostPerCallCents,
		Observations:    observations,
		Data:            receiptData,
		DurationMs:      time.Since(start).Milliseconds(),
	}, nil
}

// ValidateExternalEndpoint accepts HTTPS OpenAI-compatible base URLs with an optional /v1 suffix.
func ValidateExternalEndpoint(endpoint string) (string, error) {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(endpoint, "#") {
		return "", errors.New("runtime: external endpoint must be an HTTPS base URL without credentials, query, or fragment")
	}
	return strings.TrimSuffix(endpoint, "/v1"), nil
}

// ValidAPIKey limits credentials to visible characters permitted in a bearer header.
func ValidAPIKey(key string) bool {
	if key == "" || len(key) > 4096 {
		return false
	}
	for _, char := range key {
		if char < 0x21 || char > 0x7e {
			return false
		}
	}
	return true
}

func (a *OpenAICompatibleAdapter) authorizeExternal(req core.CapabilityRequest, grant core.ContextGrant) error {
	if a.cfg.CostPerCallCents <= 0 {
		return ErrPaidNotPermitted
	}
	if !a.MatchesExternalSettings(req) || !a.SupportsOperation(req.Operation) || req.Deterministic || req.PreferredEngineID != a.cfg.ID ||
		(grant.Role != ExternalModelExecutionRole && grant.Role != "author") || grant.TaskID == "" || grant.TaskID != req.TaskID ||
		grant.TaskRevision != req.TaskRevision || !slices.Contains(grant.AllowedScopes, req.Scope) ||
		grant.RevokedAt != nil || grant.ExpiresAt == nil || !time.Now().Before(*grant.ExpiresAt) ||
		!slices.Contains(grant.AllowedActions, ExternalInferenceAction) || slices.Contains(grant.DeniedActions, ExternalInferenceAction) {
		return ErrInferenceApproval
	}
	return nil
}

const ExternalModelExecutionRole = "external_model_executor"

func (a *OpenAICompatibleAdapter) ConfiguredModelIdentity() string { return a.cfg.Model }

func (a *OpenAICompatibleAdapter) ConfiguredRequestIdentity() string {
	return a.cfg.SettingsRevision + "\n" + a.cfg.Endpoint
}

// ExternalDestination identifies the HTTP request target and model without exposing credentials.
func (a *OpenAICompatibleAdapter) ExternalDestination() (endpoint, model string) {
	endpoint, err := ValidateExternalEndpoint(a.cfg.Endpoint)
	if err != nil || a.cfg.ID != ConfiguredExternalID {
		return "", ""
	}
	return endpoint + "/v1/chat/completions", a.cfg.Model
}

// MatchesExternalSettings binds task approval to the provider configuration shown to the user.
func (a *OpenAICompatibleAdapter) MatchesExternalSettings(req core.CapabilityRequest) bool {
	approved, _ := req.Inputs["external_settings_revision"].(string)
	return a.cfg.SettingsRevision != "" && approved == a.cfg.SettingsRevision
}

func (a *OpenAICompatibleAdapter) costObservations() []string {
	if a.cfg.ID == ConfiguredExternalID {
		return []string{"费用按设置估算，实际账单由外部服务提供。"}
	}
	return nil
}
