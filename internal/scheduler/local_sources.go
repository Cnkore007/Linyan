package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

const localSourcesKey = "local_sources"

// HasLocalSources reports whether a task has persisted source attachments.
func HasLocalSources(task core.Task) bool {
	_, exists := task.Metadata[localSourcesKey]
	return exists
}

// CreateTaskWithSources persists explicit directory selections for future runs.
func (s *Scheduler) CreateTaskWithSources(ctx context.Context, task core.Task, selections []localsource.Selection) (core.Task, error) {
	if err := localsource.Validate(selections); err != nil {
		return core.Task{}, err
	}
	if len(selections) > 0 {
		if task.Metadata == nil {
			task.Metadata = make(map[string]any)
		}
		task.Metadata[localSourcesKey] = selections
		task.LocalOnly = true
	}
	return s.CreateTask(ctx, task)
}

func taskLocalSources(task core.Task) ([]localsource.Selection, error) {
	if !HasLocalSources(task) {
		return nil, nil
	}
	data, err := json.Marshal(task.Metadata[localSourcesKey])
	if err != nil {
		return nil, err
	}
	var selections []localsource.Selection
	if err := json.Unmarshal(data, &selections); err != nil {
		return nil, err
	}
	return selections, nil
}

func localEvidence(snapshots []localsource.Snapshot) (sources, raw []string, size int) {
	for _, snapshot := range snapshots {
		sources = append(sources, snapshot.Reference)
		for _, entry := range snapshot.Entries {
			sources = append(sources, entry.Reference)
			raw = append(raw, entry.Reference+"\n"+entry.Text)
			size += len(entry.Text)
		}
	}
	return sources, raw, size
}

func filterWeeklyPeriodSnapshots(task core.Task, window weekly.Window, snapshots []localsource.Snapshot) {
	if !window.Exclusive {
		return
	}
	project := weeklyProjectID(task)
	for index := range snapshots {
		snapshots[index].Entries = slices.DeleteFunc(snapshots[index].Entries, func(entry localsource.Entry) bool {
			switch {
			case strings.HasSuffix(entry.Reference, weeklyChangeSuffix):
				change, valid := readWeeklyChange(entry.Text)
				return !valid || change.ProjectID != project || !window.Contains(change.MergedAt)
			case strings.HasSuffix(entry.Reference, weeklyReleaseSuffix):
				receipt, valid := readWeeklyReceipt(entry.Text)
				return !valid || receipt.ProjectID != project || !window.Contains(receipt.ReleasedAt)
			default:
				return false
			}
		})
	}
}

func renderLocalSources(snapshots []localsource.Snapshot, forbiddenTerms []string, weekly bool) string {
	if len(snapshots) == 0 {
		return ""
	}
	lines := []string{"## 本地来源", ""}
	for _, snapshot := range snapshots {
		label := "文件夹摘录"
		empty := "未读取到符合条件的文本文件。"
		if snapshot.Kind == "git" {
			label = "Git 提交记录"
			empty = "未读取到可用的提交记录。"
			if weekly {
				label += " · 本期"
				empty = "本期无提交记录。"
			}
		}
		lines = append(lines, fmt.Sprintf("### %s（%s）", label, redactTerms(snapshot.Reference, forbiddenTerms)), "")
		if len(snapshot.Entries) == 0 {
			lines = append(lines, "- "+empty)
		}
		for _, entry := range snapshot.Entries {
			text := entry.Text
			if localsource.IsWeeklyEvidenceFile(entry.Reference) {
				text = strings.Join(strings.Fields(text), " ")
			}
			lines = append(lines, fmt.Sprintf("- %s（来源：%s）", redactTerms(text, forbiddenTerms), redactTerms(entry.Reference, forbiddenTerms)))
		}
		if snapshot.Limited {
			lines = append(lines, "- 已达到本地读取上限，仅列出已读取部分。")
		}
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

func redactTerms(text string, forbiddenTerms []string) string {
	for _, term := range forbiddenTerms {
		if term != "" {
			text = strings.ReplaceAll(text, term, "[已屏蔽]")
		}
	}
	return text
}
