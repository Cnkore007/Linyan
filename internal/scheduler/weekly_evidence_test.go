package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestWeeklyReleaseEvidenceAndIndependentReview(t *testing.T) {
	task := core.Task{ID: "report", Kind: core.TaskKindWeeklyReport, Scope: "project:A", Title: "客户周报"}
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	mergeTime := now.Add(-48 * time.Hour)
	first := weeklyChange{SourceID: "C1", ProjectID: "A", Version: "v1", MergedAt: mergeTime, Summary: "导出功能"}
	second := weeklyChange{SourceID: "C2", ProjectID: "A", Version: "v2", MergedAt: mergeTime, Summary: "搜索优化"}
	firstCover := weeklyCoverage{SourceID: "C1", Version: "v1"}
	secondCover := weeklyCoverage{SourceID: "C2", Version: "v2"}
	release := weeklyReceipt{SourceID: "R17", ProjectID: "A", Environment: "production", Result: "success", ReleasedAt: now.Add(-24 * time.Hour), Covers: []weeklyCoverage{firstCover}}
	rollback := weeklyReceipt{SourceID: "R18", ProjectID: "A", Environment: "production", Result: "rolled_back", ReleasedAt: now.Add(-time.Hour), Revokes: "R17"}
	both := release
	both.Covers = []weeklyCoverage{secondCover, firstCover, firstCover}
	reordered := release
	reordered.Covers = []weeklyCoverage{firstCover, secondCover}
	otherProject := release
	otherProject.ProjectID = "B"
	staging := release
	staging.Environment = "staging"
	tooEarly := release
	tooEarly.ReleasedAt = mergeTime.Add(-time.Second)
	future := release
	future.ReleasedAt = now.Add(time.Second)
	wrongVersion := release
	wrongVersion.Covers = []weeklyCoverage{{SourceID: "C1", Version: "v2"}}
	sameSummary := second
	sameSummary.Summary = first.Summary
	sameID := first
	sameID.Version = "different"
	otherRollback := rollback
	otherRollback.Environment = "staging"
	rollForward := release
	rollForward.SourceID = "R19"
	rollForward.ReleasedAt = now.Add(-time.Minute)
	fullVersion := release
	fullVersion.Covers = []weeklyCoverage{{Version: "v1"}}
	sameVersion := second
	sameVersion.Version = "v1"
	for _, tt := range []struct {
		name     string
		commits  []weeklyChange
		receipts []weeklyReceipt
		released []string
	}{
		{"one receipt for two changes", []weeklyChange{first, second}, []weeklyReceipt{release}, []string{"C1"}},
		{"reordered and duplicated", []weeklyChange{second, first, first}, []weeklyReceipt{staging, staging, rollForward, rollForward}, []string{"C1"}},
		{"different project", []weeklyChange{first, second}, []weeklyReceipt{otherProject}, nil},
		{"different environment", []weeklyChange{first, second}, []weeklyReceipt{staging}, nil},
		{"rollback arrives first", []weeklyChange{first, second}, []weeklyReceipt{rollback, release, release}, nil},
		{"unrelated environment cannot roll back", []weeklyChange{first, second}, []weeklyReceipt{otherRollback, release}, []string{"C1"}},
		{"new deployment after rollback", []weeklyChange{first, second}, []weeklyReceipt{rollForward, rollback, release}, []string{"C1"}},
		{"explicit many with reordered coverage", []weeklyChange{second, first}, []weeklyReceipt{both, reordered}, []string{"C1", "C2"}},
		{"artifact version coverage", []weeklyChange{first, sameVersion}, []weeklyReceipt{fullVersion}, []string{"C1", "C2"}},
		{"before merge and after period", []weeklyChange{first, second}, []weeklyReceipt{tooEarly, future}, nil},
		{"version mismatch", []weeklyChange{first, second}, []weeklyReceipt{wrongVersion}, nil},
		{"same name distinct records", []weeklyChange{first, sameSummary}, []weeklyReceipt{release}, []string{"C1"}},
		{"conflicting same receipt ID", []weeklyChange{first, second}, []weeklyReceipt{release, both}, nil},
		{"conflicting same change ID", []weeklyChange{first, second, sameID}, []weeklyReceipt{release}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			commits := encodeWeeklyRecords(t, tt.commits)
			receipts := encodeWeeklyRecords(t, tt.receipts)
			rows := weeklyReportRows(task, now, commits, receipts, nil)
			var released []string
			for _, row := range rows {
				if len(row.Receipts) > 0 {
					released = append(released, row.Sources...)
				}
			}
			if len(rows) != 2 || !slices.Equal(released, tt.released) {
				t.Fatalf("got released %v, rows %+v, want %v", released, rows, tt.released)
			}
			content := buildWeeklyReportDraft(task, rows, true, true, "", nil, "", "")
			artifact := core.Artifact{ID: "artifact", Content: content, Sources: weeklyArtifactSources(rows), CreatedAt: now}
			input := BlindReviewInput{Task: task, Grant: policy.BuildReviewerGrant(task, "run", []string{artifact.ID}, now), Artifact: artifact, RawCommits: commits, ReleaseReceipts: receipts}
			checked, _, err := RunBlindVerification(input)
			if err != nil || checked.Verdict == "fail" || len(checked.UnverifiedItems) != 2-len(released) {
				t.Fatalf("grounded draft failed review: %+v, %v\n%s", checked, err, content)
			}
			for _, row := range rows {
				id := row.Sources[0]
				forged := strings.Join([]string{"- " + row.Summary + "（已上线｜来源：" + id + "｜发布回执：wrong-one, wrong-two）", "- 无依据功能已经上线"}, "\n")
				input.Artifact.Content = content + forged
				input.Artifact.Sources = append(slices.Clone(artifact.Sources), "wrong-one", "wrong-two")
				checked, repaired, err := RunBlindVerification(input)
				if err != nil || checked.Verdict != "fail" || len(checked.Findings) != 3 || strings.Contains(repaired, "发布回执：wrong-one") {
					t.Fatalf("blind review missed one or more false links: %+v %v\n%s", checked, err, repaired)
				}
			}
		})
	}

	rows := weeklyReportRows(task, now, encodeWeeklyRecords(t, []weeklyChange{first, second}), encodeWeeklyRecords(t, []weeklyReceipt{release}), nil)
	artifact := core.Artifact{ID: "artifact", Content: "- 搜索优化（已上线｜来源：C2｜发布回执：R17）\n- 搜索优化（已上线｜来源：C1｜发布回执：R17）", Sources: weeklyArtifactSources(rows), CreatedAt: now}
	checked, _, err := RunBlindVerification(BlindReviewInput{
		Task: task, Grant: policy.BuildReviewerGrant(task, "run", []string{artifact.ID}, now), Artifact: artifact,
		RawCommits: encodeWeeklyRecords(t, []weeklyChange{first, second}), ReleaseReceipts: encodeWeeklyRecords(t, []weeklyReceipt{release}),
	})
	if err != nil || checked.Verdict != "fail" || len(checked.Findings) != 2 || checked.Findings[0].Code != "INVALID_RELEASE_RECEIPT_LINK" || checked.Findings[1].Code != "UNSUPPORTED_RELEASE_CLAIM" {
		t.Fatalf("blind review accepted a cross-link to a real receipt: %+v, %v", checked, err)
	}

	commits := encodeWeeklyRecords(t, []weeklyChange{first, second})
	receipts := encodeWeeklyRecords(t, []weeklyReceipt{both})
	fullyGrounded := weeklyReportRows(task, now, commits, receipts, nil)
	artifact.Content = buildWeeklyReportDraft(task, fullyGrounded, true, true, "", nil, "", "")
	artifact.Sources = weeklyArtifactSources(fullyGrounded)
	input := BlindReviewInput{
		Task: task, Grant: policy.BuildReviewerGrant(task, "run", []string{artifact.ID}, now), Artifact: artifact,
		RawCommits: commits, ReleaseReceipts: receipts,
	}
	checked, _, err = RunBlindVerification(input)
	if err != nil || checked.Verdict != "pass" {
		t.Fatalf("complete structured draft did not pass: %+v, %v", checked, err)
	}
	const paraphrase = "- 搜索优化现已对生产用户开放"
	input.Artifact.Content = strings.Replace(artifact.Content, "## 本周变更\n\n", "## 本周变更\n\n"+paraphrase+"\n", 1)
	checked, _, err = RunBlindVerification(input)
	if err != nil || checked.Verdict != "warn" || len(checked.Findings) != 1 || checked.Findings[0].Code != "UNVERIFIED_WEEKLY_NARRATIVE" || checked.Findings[0].Snippet != paraphrase {
		t.Fatalf("unchecked release paraphrase passed: %+v, %v", checked, err)
	}
}

func TestWeeklyReportFromSelectedFolder(t *testing.T) {
	sched, st, _ := newTestScheduler(t)
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	records := map[string]any{
		"export" + weeklyChangeSuffix:   weeklyChange{SourceID: "C1", ProjectID: "A", Version: "v1", MergedAt: now.Add(-time.Hour), Summary: "导出功能"},
		"search" + weeklyChangeSuffix:   weeklyChange{SourceID: "C2", ProjectID: "A", Version: "v2", MergedAt: now.Add(-time.Hour), Summary: "搜索优化"},
		"release" + weeklyReleaseSuffix: weeklyReceipt{SourceID: "R17", ProjectID: "A", Environment: "production", Result: "success", ReleasedAt: now.Add(-time.Minute), Covers: []weeklyCoverage{{SourceID: "C1", Version: "v1"}}},
	}
	for name, record := range records {
		data, err := json.MarshalIndent(record, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("据传搜索已上线"), 0600); err != nil {
		t.Fatal(err)
	}
	task, err := sched.CreateTaskWithSources(ctx, core.Task{Title: "客户周报", Goal: "整理本周进展", Kind: core.TaskKindWeeklyReport, Scope: "project:A"}, []localsource.Selection{{Kind: "folder", Path: root}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := sched.RunTask(ctx, task.ID, RunOptions{ReleaseReceipts: []string{"搜索上线了"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Evidence.Verdict != "warn" || !result.Evidence.IndependentReview || !strings.Contains(result.Artifact.Content, "导出功能（已上线｜来源：C1｜发布回执：R17）") || !strings.Contains(result.Artifact.Content, "搜索优化（已合并，待确认上线｜来源：C2）") || !slices.Contains(result.Artifact.Sources, "R17") {
		t.Fatalf("unexpected source-backed result %+v\n%s", result.Evidence, result.Artifact.Content)
	}

	// A source file is no longer present when the user edits the draft. Review
	// still uses the exact permitted source version that supported this report.
	if err := os.Remove(filepath.Join(root, "release"+weeklyReleaseSuffix)); err != nil {
		t.Fatal(err)
	}
	edited, err := st.ApplyDraftEdits(ctx, task.ID, task.Revision, []store.DraftEdit{{
		ArtifactID: result.Artifact.ID, ExpectedVersion: result.Artifact.Version,
		Content: strings.Replace(result.Artifact.Content, "搜索优化（已合并，待确认上线｜来源：C2）", "搜索优化（已上线｜来源：C2｜发布回执：R17）", 1),
	}}, "", ReviewEditedWeeklyDraft)
	if err != nil || len(edited) != 1 {
		t.Fatalf("edit failed: %+v, %v", edited, err)
	}
	assertReviewVersion := func(artifact core.Artifact, verdict string, evidenceCount int) {
		t.Helper()
		detail, err := sched.GetTaskDetail(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(detail.Evidences) != evidenceCount || len(detail.UnverifiedArtifactIDs) != 0 {
			t.Fatalf("wrong version history: %+v, %+v", detail.Evidences, detail.UnverifiedArtifactIDs)
		}
		latest := detail.Evidences[0]
		if latest.ArtifactVersion != artifact.Version || latest.ArtifactContentSHA256 != artifact.ContentSHA256 || latest.Verdict != verdict || detail.Evidences[evidenceCount-1].ArtifactContentSHA256 != result.Artifact.ContentSHA256 {
			t.Fatalf("review does not bind to this version: %+v", detail.Evidences)
		}
	}
	assertReviewVersion(edited[0], "fail", 2)
	undone, err := st.UndoDraftEdit(ctx, task.ID, result.Artifact.ID, task.Revision, edited[0].Version, ReviewEditedWeeklyDraft)
	if err != nil {
		t.Fatal(err)
	}
	assertReviewVersion(undone, "warn", 3)
}

func encodeWeeklyRecords[T any](t *testing.T, records []T) []string {
	t.Helper()
	out := make([]string, 0, len(records))
	for _, record := range records {
		encoded, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(encoded))
	}
	return out
}

func TestWeeklyIntentAndSourceLinksSurviveNormalDraftWorkflow(t *testing.T) {
	sc, st, _ := newTestScheduler(t)
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	const restricted = "Secret-Name"
	const changeURL = "https://example.org/project/pull/17"
	const branchURL = "https://example.org/project/actions/runs/1/job/8"
	const mergeURL = "https://example.org/project/actions/runs/2/job/9"
	task, err := sc.CreateTask(ctx, core.Task{
		Title: "seCRET-nAME 周报", Goal: "把风险放到最前面，先给我看，别发。",
		Kind: core.TaskKindWeeklyReport, Scope: "project:A", LocalOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPolicy(ctx, core.Policy{ID: "test-terms", Scope: task.Scope, Version: 1, ForbiddenTerms: []string{restricted}}); err != nil {
		t.Fatal(err)
	}
	commits := encodeWeeklyRecords(t, []weeklyChange{{
		SourceID: "PR17", ProjectID: "A", Version: "merge-sha", Head: "branch-sha",
		MergedAt: time.Now().Add(-time.Hour), Summary: "支持 SECRET-NAME 导出", SourceURL: changeURL,
		Checks: []weeklyCheck{
			{SourceID: "job8", Name: "macOS CI", Conclusion: "cancelled", SourceURL: branchURL, SHA: "branch-sha"},
			{SourceID: "job9", Name: "CI Gate", Conclusion: "success", SourceURL: mergeURL, SHA: "merge-sha"},
		},
	}, {
		SourceID: "PR18", ProjectID: "A", Version: "next-sha",
		MergedAt: time.Now().Add(-time.Hour), Summary: "另一项变更", SourceURL: "https://example.org/%53ecret-Name",
	}})
	result := runWeeklyRuleTestTask(t, sc, task.ID, RunOptions{RawCommits: commits})
	if !weeklyRiskIsFirst(t, result.Artifact.Content) || result.Evidence.Verdict != "warn" || len(result.Evidence.Findings) != 0 {
		t.Fatalf("draft did not satisfy intent: %+v\n%s", result.Evidence, result.Artifact.Content)
	}
	for _, want := range []string{"[PR17](" + changeURL + ")", "分支头检查：macOS CI，结论 cancelled（来源：[job8](" + branchURL + ")）", "合并提交检查：CI Gate，结论 success（来源：[job9](" + mergeURL + ")）", "待确认上线"} {
		if !strings.Contains(result.Artifact.Content, want) {
			t.Fatalf("draft missing %q:\n%s", want, result.Artifact.Content)
		}
	}
	observations := strings.Join(result.Evidence.Observations, "\n")
	if !strings.Contains(observations, "首节顺序已与本次要求核对") || !strings.Contains(observations, "对外发送动作记录") {
		t.Fatalf("intent checks missing: %s", observations)
	}
	if weeklyRestrictedDraft(result.Artifact.Title+result.Artifact.Content+strings.Join(result.Artifact.Sources, " ")+observations+strings.Join(result.Evidence.UnverifiedItems, " "), []string{restricted}) {
		t.Fatal("restricted content crossed the report output boundary")
	}
	edit := store.DraftEdit{ArtifactID: result.Artifact.ID, ExpectedVersion: result.Artifact.Version}
	edit.Content = result.Artifact.Content + "\n加一句 SeCrEt-NaMe"
	if _, err := st.ApplyDraftEdits(ctx, task.ID, task.Revision, []store.DraftEdit{edit}, "", ReviewEditedWeeklyDraft); !errors.Is(err, ErrWeeklyRestrictedDraft) {
		t.Fatalf("restricted edit should roll back, got %v", err)
	}
	preview, err := st.PreviewDraftEdits(ctx, task.ID, task.Revision, []store.DraftEdit{edit})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckWeeklyEditPreview(ctx, st, task.ID, preview); !errors.Is(err, ErrWeeklyRestrictedDraft) {
		t.Fatalf("restricted preview should be blocked, got %v", err)
	}
	edit.Content = strings.Replace(result.Artifact.Content, "## 风险与待确认", "## 前置说明\n\n## 风险与待确认", 1)
	edit.Content = strings.Replace(edit.Content, changeURL, "https://example.org/project/pull/99", 1)
	if _, err := st.ApplyDraftEdits(ctx, task.ID, task.Revision, []store.DraftEdit{edit}, "", ReviewEditedWeeklyDraft); err != nil {
		t.Fatal(err)
	}
	reviews, err := st.ListEvidencesByTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, review := range reviews {
		if review.ArtifactVersion != result.Artifact.Version+1 {
			continue
		}
		codes := make(map[string]bool)
		for _, finding := range review.Findings {
			codes[finding.Code] = true
		}
		if review.Verdict != "fail" || !codes["INVALID_CHANGE_SOURCE_LINK"] || !codes["WEEKLY_SECTION_ORDER"] {
			t.Fatalf("swapped link and changed order should fail review: %+v", review)
		}
		return
	}
	t.Fatal("missing independent review of the edited artifact")
}

func TestWeeklyDuplicateMergePreservesEverySourceAndRequiresCoverage(t *testing.T) {
	const version = "b7cb3b29ea07dc2f0dd50cafc576327066b2926d"
	now := time.Now().UTC()
	changes := encodeWeeklyRecords(t, []weeklyChange{
		{SourceID: "PR7", ProjectID: "A", Version: version, MergedAt: now.Add(-2 * time.Hour), Summary: "修复导出", SourceURL: "https://example.org/pull/7"},
		{SourceID: "PR8", ProjectID: "A", Version: version, MergedAt: now.Add(-2 * time.Hour), Summary: "保留容量限制", SourceURL: "https://example.org/pull/8"},
	})
	receipt := weeklyReceipt{SourceID: "R1", ProjectID: "A", Environment: "production", Result: "success", ReleasedAt: now.Add(-time.Hour), Covers: []weeklyCoverage{{SourceID: "PR7", Version: version}}}
	task := core.Task{ID: "report", Kind: core.TaskKindWeeklyReport, Scope: "project:A", Title: "周报"}
	verify := func() (string, core.Evidence) {
		t.Helper()
		receipts := encodeWeeklyRecords(t, []weeklyReceipt{receipt})
		rows := weeklyReportRows(task, now, changes, receipts, nil)
		if len(rows) != 1 || !slices.Equal(rows[0].Sources, []string{"PR7", "PR8"}) {
			t.Fatalf("merge did not preserve both references: %+v", rows)
		}
		content := buildWeeklyReportDraft(task, rows, true, true, "", nil, "", "")
		artifact := core.Artifact{ID: "weekly", Content: content, Sources: weeklyArtifactSources(rows), CreatedAt: now}
		review, _, err := RunBlindVerification(BlindReviewInput{Task: task, Artifact: artifact, Grant: policy.BuildReviewerGrant(task, "run", []string{artifact.ID}, now), RawCommits: changes, ReleaseReceipts: receipts})
		if err != nil {
			t.Fatal(err)
		}
		return content, review
	}
	content, evidence := verify()
	if !strings.Contains(content, "修复导出；保留容量限制（已合并，待确认上线｜来源：[PR7](https://example.org/pull/7), [PR8](https://example.org/pull/8)）") || evidence.Verdict != "warn" {
		t.Fatalf("partial receipt overstated or lost evidence: %s\n%+v", content, evidence)
	}
	receipt.Covers = []weeklyCoverage{{Version: version}}
	content, evidence = verify()
	if !strings.Contains(content, "修复导出；保留容量限制（已上线") || evidence.Verdict != "pass" {
		t.Fatalf("full receipt failed review: %s\n%+v", content, evidence)
	}
}
