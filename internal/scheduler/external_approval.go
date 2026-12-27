package scheduler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

var errExternalApproval = errors.New("任务或服务配置已变化，请重新预览并明确授权上传和付费")

type ExternalApprovalPreview struct {
	ApprovalToken    string `json:"approval_token"`
	TaskRevision     int    `json:"task_revision"`
	SettingsRevision string `json:"settings_revision"`
	Prompt           string `json:"prompt"`
	BudgetCapCents   int64  `json:"budget_cap_cents"`
}

func (s *Scheduler) PreviewExternalApproval(ctx context.Context, taskID, settingsRevision string, budget int64) (ExternalApprovalPreview, error) {
	var preview ExternalApprovalPreview
	task, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return preview, err
	}
	if task == nil || task.Status == core.TaskStatusCancelled || task.LocalOnly || task.Kind != core.TaskKindGeneral ||
		HasLocalSources(*task) || task.BudgetCapCents <= 0 || budget <= 0 || settingsRevision == "" {
		return preview, errExternalApproval
	}
	prompt, err := runtime.ConfiguredPrompt(core.CapabilityRequest{Inputs: map[string]any{"prompt": externalTaskPrompt(*task)}})
	if err != nil {
		return preview, err
	}
	preview = ExternalApprovalPreview{
		TaskRevision: task.Revision, SettingsRevision: settingsRevision, Prompt: prompt,
		BudgetCapCents: minCap(task.BudgetCapCents, budget),
	}
	preview.ApprovalToken = rand.Text()
	binding := externalApprovalBinding(settingsRevision, prompt, preview.BudgetCapCents)
	if err := s.store.SaveExternalApproval(ctx, digestString(preview.ApprovalToken), task.ID, task.Revision, binding, time.Now().Add(15*time.Minute)); err != nil {
		return ExternalApprovalPreview{}, err
	}
	return preview, nil
}

func externalTaskPrompt(task core.Task) string {
	if strings.TrimSpace(task.Goal) == "" {
		return task.Title
	}
	return task.Goal
}

func externalApprovalBinding(settingsRevision, prompt string, budget int64) string {
	data, _ := json.Marshal(struct {
		SettingsRevision string
		Prompt           string
		Budget           int64
	}{settingsRevision, prompt, budget})
	return digestString(string(data))
}

func digestString(value string) string {
	result := sha256.Sum256([]byte(value))
	return hex.EncodeToString(result[:])
}

func (s *Scheduler) WithdrawExternalApproval(ctx context.Context, taskID, token string) error {
	return s.store.RevokeExternalApproval(ctx, digestString(token), taskID)
}
