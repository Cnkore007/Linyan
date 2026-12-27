package scheduler

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

// SwarmPlanRequest describes a multi-step collaboration and verification request.
type SwarmPlanRequest struct {
	InterfaceFrozen       bool                  `json:"interface_frozen"`
	HasIsolatedWorkspace  bool                  `json:"has_isolated_workspace"`
	ReviewerIsolationCaps runtime.IsolationCaps `json:"reviewer_isolation_caps"`
}

// SwarmPlan strictly separates parallel file conflict avoidance from true permission isolation.
type SwarmPlan struct {
	ExecutionMode  string `json:"execution_mode"` // "parallel_isolated_worktree" or "serial"
	ReviewStatus   string `json:"review_status"`  // "isolated_blind_review" or "unisolated_self_check"
	ParallelReason string `json:"parallel_reason"`
	ReviewReason   string `json:"review_reason"`
}

// PlanSwarmExecution guarantees that a Git worktree alone is NEVER treated as permission isolation,
// and missing IsolationCaps NEVER earn the "isolated_blind_review" label.
func PlanSwarmExecution(req SwarmPlanRequest) SwarmPlan {
	var plan SwarmPlan
	if req.InterfaceFrozen && req.HasIsolatedWorkspace {
		plan.ExecutionMode = "parallel_isolated_worktree"
		plan.ParallelReason = "接口已冻结且具备独立工作副本，可并行修改后显式合并。"
	} else {
		plan.ExecutionMode = "serial"
		if !req.InterfaceFrozen {
			plan.ParallelReason = "接口尚未冻结，按依赖顺序串行执行。"
		} else {
			plan.ParallelReason = "缺少独立工作副本，避免写冲突按串行执行。"
		}
	}

	caps := req.ReviewerIsolationCaps
	if caps.CleanSession && caps.ReadOnlyWorkspace && caps.ControlledNetwork && caps.ControlledTools && caps.IsolatedCredentials {
		plan.ReviewStatus = "isolated_blind_review"
		plan.ReviewReason = "复核环境具备干净会话、只读目录、受控网络、受控工具与独立凭据。"
	} else {
		plan.ReviewStatus = "unisolated_self_check"
		plan.ReviewReason = "当前环境未满足全部隔离能力，不得标记为已隔离盲审。"
	}
	return plan
}

// VerifyCSVRoundTrip independently parses a CSV output and checks every cell
// (including Chinese UTF-8, quotes, embedded newlines, and empty cells) against expectedRows.
// Requires a blind reviewer grant and reports the exact minimal counterexample on mismatch.
func VerifyCSVRoundTrip(grant core.ContextGrant, taskID string, expectedRows [][]string, csvPayload string) (core.Evidence, error) {
	if grant.Role != "reviewer" || !grant.HideAuthorClaims {
		return core.Evidence{}, fmt.Errorf("csv_verifier: requires independent blind reviewer grant")
	}

	digest := sha256.Sum256([]byte(csvPayload))
	ev := core.Evidence{
		ID:                store.NewID("ev-csv"),
		TaskID:            taskID,
		RunID:             grant.RunID,
		CheckMethod:       "csv_independent_readback_v1",
		InputDigest:       hex.EncodeToString(digest[:]),
		Verdict:           "pass",
		IndependentReview: true,
		CreatedAt:         time.Now().UTC(),
	}

	r := csv.NewReader(strings.NewReader(csvPayload))
	r.FieldsPerRecord = -1
	actualRows, err := r.ReadAll()
	if err != nil {
		ev.Verdict = "fail"
		ev.Findings = append(ev.Findings, core.EvidenceFinding{
			Severity:       "error",
			Code:           "CSV_PARSE_ERROR",
			Message:        fmt.Sprintf("独立解析器读回失败：%v", err),
			Recommendation: "检查引号转义与换行字段包裹格式",
		})
		return ev, nil
	}

	if len(actualRows) != len(expectedRows) {
		ev.Verdict = "fail"
		ev.Findings = append(ev.Findings, core.EvidenceFinding{
			Severity:       "error",
			Code:           "CSV_ROW_COUNT_MISMATCH",
			Message:        fmt.Sprintf("行数不一致：期望 %d 行，读回 %d 行", len(expectedRows), len(actualRows)),
			Recommendation: "检查字段内换行是否正确加双引号",
		})
		return ev, nil
	}

	for rowIdx := range expectedRows {
		expRow := expectedRows[rowIdx]
		actRow := actualRows[rowIdx]
		if len(actRow) != len(expRow) {
			ev.Verdict = "fail"
			ev.Findings = append(ev.Findings, core.EvidenceFinding{
				Severity:       "error",
				Code:           "CSV_COL_COUNT_MISMATCH",
				Message:        fmt.Sprintf("第 %d 行列数不一致：期望 %d，读回 %d", rowIdx+1, len(expRow), len(actRow)),
				Snippet:        fmt.Sprintf("expected=%q actual=%q", expRow, actRow),
				Recommendation: "检查逗号与双引号转义",
			})
			return ev, nil
		}
		for colIdx := range expRow {
			if actRow[colIdx] != expRow[colIdx] {
				ev.Verdict = "fail"
				ev.Findings = append(ev.Findings, core.EvidenceFinding{
					Severity:       "error",
					Code:           "CSV_CELL_MISMATCH",
					Message:        fmt.Sprintf("最小反例（第 %d 行第 %d 列）：期望 %q，读回 %q", rowIdx+1, colIdx+1, expRow[colIdx], actRow[colIdx]),
					Snippet:        actRow[colIdx],
					Recommendation: "修复导出转义后重新运行独立读回测试",
				})
				return ev, nil
			}
		}
	}

	ev.Observations = append(ev.Observations, fmt.Sprintf("独立 CSV 解析器读回校验通过（共 %d 行，含中文/引号/换行/空值）", len(actualRows)))
	return ev, nil
}
