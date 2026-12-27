package scheduler

import (
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
)

const (
	weeklyChangeSuffix  = localsource.WeeklyChangeSuffix
	weeklyReleaseSuffix = localsource.WeeklyReleaseSuffix
	weeklyEnvironment   = "production"
	weeklyPending       = "已合并，待确认上线"
	weeklyReleased      = "已上线"
)

var weeklyID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+\-]{0,127}$`)

// Structured weekly evidence uses one JSON object per raw input or selected evidence file.
// A coverage entry with a source ID binds to that exact change and version. An
// entry with only a version explicitly covers every change of that artifact version.
type weeklyChange struct {
	SourceID  string    `json:"source_id"`
	ProjectID string    `json:"project_id"`
	Version   string    `json:"version"`
	MergedAt  time.Time `json:"merged_at"`
	Summary   string    `json:"summary"`
}

type weeklyCoverage struct {
	SourceID string `json:"source_id,omitempty"`
	Version  string `json:"version"`
}

type weeklyReceipt struct {
	SourceID    string           `json:"source_id"`
	ProjectID   string           `json:"project_id"`
	Environment string           `json:"environment"`
	Result      string           `json:"result"`
	ReleasedAt  time.Time        `json:"released_at"`
	Covers      []weeklyCoverage `json:"covers,omitempty"`
	Revokes     string           `json:"revokes,omitempty"`
}

type weeklyReportRow struct {
	Summary  string
	Sources  []string
	Change   weeklyChange
	Receipts []weeklyReceipt
}

func (row weeklyReportRow) receiptIDs() []string {
	ids := make([]string, 0, len(row.Receipts))
	for _, receipt := range row.Receipts {
		ids = append(ids, receipt.SourceID)
	}
	return ids
}

func weeklyProjectID(task core.Task) string {
	if task.ProjectID != "" {
		return task.ProjectID
	}
	project, ok := strings.CutPrefix(task.Scope, "project:")
	if !ok {
		return ""
	}
	return project
}

func readWeeklyChange(raw string) (weeklyChange, bool) {
	var change weeklyChange
	if json.Unmarshal([]byte(raw), &change, json.RejectUnknownMembers(true)) != nil ||
		!weeklyID.MatchString(change.SourceID) || !weeklyID.MatchString(change.ProjectID) ||
		!weeklyID.MatchString(change.Version) || change.MergedAt.IsZero() {
		return weeklyChange{}, false
	}
	change.MergedAt = change.MergedAt.UTC()
	change.Summary = strings.Join(strings.Fields(change.Summary), " ")
	return change, change.Summary != ""
}

func readWeeklyReceipt(raw string) (weeklyReceipt, bool) {
	var receipt weeklyReceipt
	if json.Unmarshal([]byte(raw), &receipt, json.RejectUnknownMembers(true)) != nil ||
		!weeklyID.MatchString(receipt.SourceID) || !weeklyID.MatchString(receipt.ProjectID) ||
		!weeklyID.MatchString(receipt.Environment) || receipt.ReleasedAt.IsZero() ||
		(receipt.Revokes != "" && !weeklyID.MatchString(receipt.Revokes)) || receipt.Revokes == receipt.SourceID {
		return weeklyReceipt{}, false
	}
	switch receipt.Result {
	case "success":
		if receipt.Revokes != "" || len(receipt.Covers) == 0 {
			return weeklyReceipt{}, false
		}
	case "revoked", "rolled_back":
		if receipt.Revokes == "" && len(receipt.Covers) == 0 {
			return weeklyReceipt{}, false
		}
	default:
		return weeklyReceipt{}, false
	}
	for _, match := range receipt.Covers {
		if !weeklyID.MatchString(match.Version) || (match.SourceID != "" && !weeklyID.MatchString(match.SourceID)) {
			return weeklyReceipt{}, false
		}
	}
	sort.Slice(receipt.Covers, func(i, j int) bool {
		left, right := receipt.Covers[i], receipt.Covers[j]
		if left.SourceID == right.SourceID {
			return left.Version < right.Version
		}
		return left.SourceID < right.SourceID
	})
	receipt.Covers = slices.Compact(receipt.Covers)
	receipt.ReleasedAt = receipt.ReleasedAt.UTC()
	return receipt, true
}

func (receipt weeklyReceipt) covers(change weeklyChange) bool {
	for _, match := range receipt.Covers {
		if match.Version == change.Version && (match.SourceID == "" || match.SourceID == change.SourceID) {
			return true
		}
	}
	return false
}

func (receipt weeklyReceipt) conflictsWith(other weeklyReceipt) bool {
	return receipt.ProjectID != other.ProjectID || receipt.Environment != other.Environment ||
		receipt.Result != other.Result || receipt.ReleasedAt != other.ReleasedAt ||
		receipt.Revokes != other.Revokes || !slices.Equal(receipt.Covers, other.Covers)
}

// weeklyReportRows reconstructs facts from raw inputs only. Author and reviewer
// build their own rows from the same input snapshot without passing author links.
func weeklyReportRows(task core.Task, asOf time.Time, commits, receipts, localRaw []string) []weeklyReportRow {
	project := weeklyProjectID(task)
	since := asOf.AddDate(0, 0, -7)
	changes := make(map[string]weeklyChange)
	seenChanges := make(map[string]weeklyChange)
	ambiguousChanges := make(map[string]bool)
	var legacy []string
	addChange := func(raw string, allowLegacy bool) {
		if change, valid := readWeeklyChange(raw); valid {
			if change.ProjectID != project {
				return
			}
			if previous, exists := seenChanges[change.SourceID]; exists && previous != change {
				ambiguousChanges[change.SourceID] = true
			}
			seenChanges[change.SourceID] = change
			if !change.MergedAt.Before(since) && !change.MergedAt.After(asOf) {
				changes[change.SourceID] = change
			}
		} else if allowLegacy && !strings.HasPrefix(strings.TrimSpace(raw), "{") {
			legacy = append(legacy, raw)
		}
	}

	receiptVariants := make(map[string][]weeklyReceipt)
	addReceipt := func(raw string) {
		if receipt, valid := readWeeklyReceipt(raw); valid && receipt.ProjectID == project && receipt.Environment == weeklyEnvironment {
			variants := receiptVariants[receipt.SourceID]
			for _, previous := range variants {
				if !receipt.conflictsWith(previous) {
					return
				}
			}
			receiptVariants[receipt.SourceID] = append(variants, receipt)
		}
	}
	for _, raw := range commits {
		addChange(raw, true)
	}
	for _, raw := range receipts {
		addReceipt(raw)
	}
	for _, input := range localRaw {
		ref, raw, ok := strings.Cut(input, "\n")
		if !ok {
			continue
		}
		switch {
		case strings.HasSuffix(ref, weeklyChangeSuffix):
			addChange(raw, false)
		case strings.HasSuffix(ref, weeklyReleaseSuffix):
			addReceipt(raw)
		}
	}

	var rows []weeklyReportRow
	for _, change := range changes {
		row := weeklyReportRow{Summary: change.Summary, Sources: []string{change.SourceID}, Change: change}
		if !ambiguousChanges[change.SourceID] {
			row.Receipts = attachedWeeklyReceipts(change, asOf, receiptVariants)
		} else {
			row.Summary = "变更记录有冲突"
		}
		rows = append(rows, row)
	}
	legacyEntries, _ := DeduplicateCommits(legacy)
	for _, entry := range legacyEntries {
		rows = append(rows, weeklyReportRow{Summary: entry.Summary, Sources: strings.Split(entry.Source, ", ")})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Sources[0] < rows[j].Sources[0] })
	return rows
}

func attachedWeeklyReceipts(change weeklyChange, asOf time.Time, variants map[string][]weeklyReceipt) []weeklyReceipt {
	var successes []weeklyReceipt
	var revoked = make(map[string]time.Time)
	var lastRollback time.Time
	for _, records := range variants {
		for _, receipt := range records {
			if receipt.ReleasedAt.Before(change.MergedAt) || receipt.ReleasedAt.After(asOf) {
				continue
			}
			if receipt.Result == "success" {
				if !receipt.covers(change) {
					continue
				}
				if len(records) > 1 {
					return nil
				}
				successes = append(successes, receipt)
				continue
			}
			if receipt.Revokes != "" {
				if receipt.ReleasedAt.After(revoked[receipt.Revokes]) {
					revoked[receipt.Revokes] = receipt.ReleasedAt
				}
				continue
			}
			if receipt.covers(change) && receipt.ReleasedAt.After(lastRollback) {
				lastRollback = receipt.ReleasedAt
			}
		}
	}
	var matches []weeklyReceipt
	for _, receipt := range successes {
		if receipt.ReleasedAt.After(lastRollback) && receipt.ReleasedAt.After(revoked[receipt.SourceID]) {
			matches = append(matches, receipt)
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].SourceID < matches[j].SourceID })
	return matches
}

func weeklyArtifactSources(rows []weeklyReportRow) []string {
	var sources []string
	for _, row := range rows {
		sources = append(sources, row.Sources...)
		sources = append(sources, row.receiptIDs()...)
	}
	sort.Strings(sources)
	return slices.Compact(sources)
}

func weeklySourceExcerpts(snapshots []localsource.Snapshot) []localsource.Snapshot {
	var excerpts []localsource.Snapshot
	for _, snapshot := range snapshots {
		filtered := snapshot
		filtered.Entries = nil
		for _, entry := range snapshot.Entries {
			if !localsource.IsWeeklyEvidenceFile(entry.Reference) {
				filtered.Entries = append(filtered.Entries, entry)
			}
		}
		if len(filtered.Entries) > 0 || len(snapshot.Entries) == 0 || snapshot.Limited {
			excerpts = append(excerpts, filtered)
		}
	}
	return excerpts
}

func weeklyLegacySource(summary string) string {
	digest := sha256.Sum256([]byte(summary))
	return fmt.Sprintf("legacy-commit-%x", digest[:16])
}
