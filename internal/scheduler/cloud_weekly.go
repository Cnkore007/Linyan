package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

const cloudWeeklyMetadata = "cloud_weekly_stages"

func allowsCloudWeekly(task core.Task) bool {
	allowed, _ := task.Metadata[cloudWeeklyMetadata].(bool)
	return task.Kind == core.TaskKindWeeklyReport && allowed && HasLocalSources(task) && weeklyProjectID(task) != ""
}

// CreateCloudWeeklyTask selects structured evidence for a future preview. The task
// still needs a separate approval for each outbound request.
func (s *Scheduler) CreateCloudWeeklyTask(ctx context.Context, task core.Task, selections []localsource.Selection) (core.Task, error) {
	if task.Kind != core.TaskKindWeeklyReport || task.LocalOnly || task.BudgetCapCents <= 0 || weeklyProjectID(task) == "" || len(selections) == 0 {
		return core.Task{}, errors.New("分步云端周报需要项目、明确选择的证据目录以及本次费用上限")
	}
	if err := localsource.Validate(selections); err != nil {
		return core.Task{}, err
	}
	if task.Metadata == nil {
		task.Metadata = make(map[string]any)
	}
	task.Metadata[localSourcesKey] = selections
	task.Metadata[cloudWeeklyMetadata] = true
	return s.CreateTask(ctx, task)
}

type cloudWeeklyInput struct {
	AsOf     time.Time `json:"as_of"`
	Changes  []string  `json:"changes"`
	Receipts []string  `json:"receipts"`

	readerOutputs map[string]string
	sourceCount   int
}

// collectCloudWeeklyInput snapshots only validated evidence in the current project.
// Directory paths, generic excerpts, remembered rules and history stay local.
func collectCloudWeeklyInput(ctx context.Context, task core.Task, step string, graph executionGraph) (*cloudWeeklyInput, error) {
	if !allowsCloudWeekly(task) || step != externalPlanning && step != externalDraft && step != "" {
		return nil, nil
	}
	selections, err := taskLocalSources(task)
	if err != nil {
		return nil, err
	}
	asOf := task.CreatedAt.UTC()
	readers := graph.readers()
	window := weekly.EvidenceWindow(task, asOf)
	var snapshots []localsource.Snapshot
	var readerOutputs map[string]string
	if len(readers) != 0 && len(readers[0].SourceIndexes) != 0 {
		if !validGraphReaderGroups(readers, len(selections)) {
			return nil, errGraphInputsChanged
		}
		groups := make([][]int, 0, len(readers))
		for _, reader := range readers {
			groups = append(groups, reader.SourceIndexes)
		}
		snapshots, err = localsource.CollectGroups(ctx, selections, groups, window.Start, window.EndExclusive())
		if err == nil {
			readerOutputs = make(map[string]string, len(readers))
			for _, reader := range readers {
				group := make([]localsource.Snapshot, 0, len(reader.SourceIndexes))
				for _, index := range reader.SourceIndexes {
					group = append(group, snapshots[index-1])
				}
				readerOutputs[reader.ID] = graphDigest(group)
			}
		}
	} else {
		snapshots, err = localsource.CollectWindow(ctx, selections, window.Start, window.EndExclusive())
	}
	if err != nil {
		return nil, err
	}
	_, raw, _ := localEvidence(snapshots)
	rows := weeklyReportRowsInWindow(task, window, nil, nil, raw)
	input := &cloudWeeklyInput{AsOf: asOf, readerOutputs: readerOutputs, sourceCount: len(selections)}
	seenReceipts := make(map[string]bool)
	for _, row := range rows {
		if row.Conflict {
			return nil, errors.New("结构化合并记录存在冲突，请先在本机核对")
		}
		for _, change := range row.Changes {
			data, err := json.Marshal(change)
			if err != nil {
				return nil, err
			}
			input.Changes = append(input.Changes, string(data))
		}
		for _, receipt := range row.Receipts {
			if seenReceipts[receipt.SourceID] {
				continue
			}
			seenReceipts[receipt.SourceID] = true
			data, err := json.Marshal(receipt)
			if err != nil {
				return nil, err
			}
			input.Receipts = append(input.Receipts, string(data))
		}
	}
	if len(input.Changes) == 0 && step != externalPlanning {
		return nil, errors.New("当前项目所选范围没有可预览的结构化合并记录")
	}
	return input, nil
}

func (input cloudWeeklyInput) addDraftFields(preview *ExternalApprovalPreview, task core.Task, intent *store.WeeklyIntentSnapshot) {
	rows := weeklyReportRows(task, input.AsOf, input.Changes, input.Receipts, nil)
	const instruction = "按下列已核对的 Markdown 结构起草中文版周报。保留每条记录的状态、来源链接和风险节顺序，只调整叙述。没有正式上线回执的变更只能写为已合并，待确认上线。只生成草稿。"
	riskFirst, _, _ := resolveWeeklyRiskOrder(task, nil, false)
	hasTemplate := false
	if intent != nil {
		riskFirst = intent.RiskFirst
		hasTemplate = !slices.Contains(intent.MissingInputs, "adopted_weekly_template")
	}
	layout := buildWeeklyReportDraft(task, rows, riskFirst, hasTemplate, "", nil, "", "")
	preview.Fields = append(preview.Fields,
		ExternalInputField{Name: "instructions", Value: instruction},
		ExternalInputField{Name: "evidence_layout", Value: layout},
	)
	for _, row := range rows {
		for _, change := range row.Changes {
			preview.SourceRefs = append(preview.SourceRefs, fmt.Sprintf("change:%s@%s", change.SourceID, change.Version))
		}
	}
	for _, claim := range append(append([]string{}, input.Changes...), input.Receipts...) {
		preview.SourceRefs = append(preview.SourceRefs, "evidence-sha256:"+digestString(claim))
	}
	preview.Prompt = strings.Join([]string{instruction, "任务文字：\n" + preview.Prompt, "已核对草稿：\n" + layout}, "\n\n")
}

// A missing production receipt is an expected warning for an explicitly unconfirmed change.
// Narrative warnings and verification failures prevent publication of the provider draft.
func cloudWeeklyDraftVerified(evidence core.Evidence) bool {
	return (evidence.Verdict == "pass" || evidence.Verdict == "warn") && len(evidence.Findings) == 0
}
