package scheduler

import (
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

const (
	weeklyChangeSuffix  = localsource.WeeklyChangeSuffix
	weeklyReleaseSuffix = localsource.WeeklyReleaseSuffix
	weeklyEnvironment   = "production"
	weeklyPending       = "已合并，待确认上线"
	weeklyReleased      = "已上线"
)

var weeklyID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+\-]{0,127}$`)
var weeklyCommitSHA = regexp.MustCompile(`(?i)^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

// Structured weekly evidence uses one JSON object per raw input or selected evidence file.
// A coverage entry with a source ID binds to that exact change and version. An
// entry with only a version explicitly covers every change of that artifact version.
type weeklyChange struct {
	SourceID  string        `json:"source_id"`
	SourceURL string        `json:"source_url,omitempty"`
	Head      string        `json:"head,omitempty"`
	Checks    []weeklyCheck `json:"checks,omitempty"`
	ProjectID string        `json:"project_id"`
	Version   string        `json:"version"`
	MergedAt  time.Time     `json:"merged_at"`
	Summary   string        `json:"summary"`
}

type weeklyCheck struct {
	SourceID   string `json:"source_id"`
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	SourceURL  string `json:"source_url"`
	SHA        string `json:"sha"`
}

func (check weeklyCheck) line(change weeklyChange, terms []string) string {
	scope := "合并提交"
	if check.SHA == change.Head && change.Head != change.Version {
		scope = "分支头"
	}
	return weeklyRedact(fmt.Sprintf("- %s · %s检查：%s，结论 %s（来源：%s）",
		change.SourceID, scope, weeklySummary(check.Name, terms), check.Conclusion,
		weeklyEvidenceReference(check.SourceID, check.SourceURL, terms)), terms)
}

type weeklyCoverage struct {
	SourceID string `json:"source_id,omitempty"`
	Version  string `json:"version"`
}

type weeklyReceipt struct {
	SourceID    string           `json:"source_id"`
	SourceURL   string           `json:"source_url,omitempty"`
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
	Changes  []weeklyChange
	Receipts []weeklyReceipt
	Conflict bool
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
	change.SourceURL = weeklyPublicURL(change.SourceURL)
	for i := range change.Checks {
		check := &change.Checks[i]
		check.Name = strings.Join(strings.Fields(check.Name), " ")
		check.SourceURL = weeklyPublicURL(check.SourceURL)
	}
	change.Checks = slices.DeleteFunc(change.Checks, func(check weeklyCheck) bool {
		if !weeklyID.MatchString(check.SourceID) || check.Name == "" || check.SourceURL == "" ||
			!weeklyID.MatchString(check.SHA) || (check.SHA != change.Head && check.SHA != change.Version) {
			return true
		}
		switch check.Conclusion {
		case "success", "failure", "cancelled", "skipped", "neutral", "timed_out", "action_required", "stale":
			return false
		}
		return true
	})
	sort.Slice(change.Checks, func(i, j int) bool { return change.Checks[i].SourceID < change.Checks[j].SourceID })
	change.Checks = slices.Compact(change.Checks)
	if len(change.Checks) == 0 {
		change.Checks = nil
	}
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
	receipt.SourceURL = weeklyPublicURL(receipt.SourceURL)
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
	return receipt.SourceURL != other.SourceURL || receipt.ProjectID != other.ProjectID || receipt.Environment != other.Environment ||
		receipt.Result != other.Result || receipt.ReleasedAt != other.ReleasedAt ||
		receipt.Revokes != other.Revokes || !slices.Equal(receipt.Covers, other.Covers)
}

// weeklyReportRows reconstructs facts from raw inputs only. Author and reviewer
// build their own rows from the same input snapshot without passing author links.
func weeklyReportRows(task core.Task, asOf time.Time, commits, receipts, localRaw []string) []weeklyReportRow {
	return weeklyReportRowsInWindow(task, weekly.EvidenceWindow(task, asOf), commits, receipts, localRaw)
}

func weeklyReportRowsInWindow(task core.Task, window weekly.Window, commits, receipts, localRaw []string) []weeklyReportRow {
	project := weeklyProjectID(task)
	changes := make(map[string]weeklyChange)
	seenChanges := make(map[string]weeklyChange)
	ambiguousChanges := make(map[string]bool)
	var legacy []string
	addChange := func(raw string, allowLegacy bool) {
		if change, valid := readWeeklyChange(raw); valid {
			if change.ProjectID != project {
				return
			}
			if previous, exists := seenChanges[change.SourceID]; exists && !reflect.DeepEqual(previous, change) {
				ambiguousChanges[change.SourceID] = true
			}
			seenChanges[change.SourceID] = change
			if window.Contains(change.MergedAt) {
				changes[change.SourceID] = change
			}
		} else if allowLegacy && !window.Exclusive && !strings.HasPrefix(strings.TrimSpace(raw), "{") {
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
		row := weeklyReportRow{Summary: change.Summary, Sources: []string{change.SourceID}, Changes: []weeklyChange{change}}
		if !ambiguousChanges[change.SourceID] {
			row.Receipts = attachedWeeklyReceipts(change, window, receiptVariants)
		} else {
			row.Summary = "变更记录有冲突"
			row.Changes[0].SourceURL = ""
			row.Changes[0].Checks = nil
			row.Conflict = true
		}
		rows = append(rows, row)
	}
	rows = deduplicateWeeklyMerges(rows)
	legacyEntries, _ := DeduplicateCommits(legacy)
	for _, entry := range legacyEntries {
		rows = append(rows, weeklyReportRow{Summary: entry.Summary, Sources: strings.Split(entry.Source, ", ")})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Sources[0] < rows[j].Sources[0] })
	return rows
}

// A merged version may appear under several records. Retain each original
// reference and only assert a release when a receipt covers every record.
func deduplicateWeeklyMerges(rows []weeklyReportRow) []weeklyReportRow {
	slices.SortFunc(rows, func(a, b weeklyReportRow) int { return strings.Compare(a.Sources[0], b.Sources[0]) })
	byVersion := make(map[string]int)
	var grouped []weeklyReportRow
	for _, row := range rows {
		if row.Conflict || !weeklyCommitSHA.MatchString(row.Changes[0].Version) {
			grouped = append(grouped, row)
			continue
		}
		version := row.Changes[0].Version
		if index, exists := byVersion[version]; exists {
			group := &grouped[index]
			if !slices.ContainsFunc(group.Changes, func(change weeklyChange) bool { return change.Summary == row.Summary }) {
				group.Summary += "；" + row.Summary
			}
			group.Sources = append(group.Sources, row.Sources...)
			group.Changes = append(group.Changes, row.Changes...)
			ids := row.receiptIDs()
			group.Receipts = slices.DeleteFunc(group.Receipts, func(receipt weeklyReceipt) bool { return !slices.Contains(ids, receipt.SourceID) })
			continue
		}
		byVersion[version] = len(grouped)
		grouped = append(grouped, row)
	}
	return grouped
}

func attachedWeeklyReceipts(change weeklyChange, window weekly.Window, variants map[string][]weeklyReceipt) []weeklyReceipt {
	var successes []weeklyReceipt
	var revoked = make(map[string]time.Time)
	var lastRollback time.Time
	for _, records := range variants {
		for _, receipt := range records {
			if receipt.ReleasedAt.Before(change.MergedAt) || !window.Contains(receipt.ReleasedAt) {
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

// Links are supplied by the selected evidence. Keep their destination verbatim
// and reject URLs that cannot safely appear as a Markdown link destination.
func weeklyPublicURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		strings.ContainsAny(raw, " \t\r\n<>()[]\\") {
		return ""
	}
	return raw
}

func weeklyEvidenceReference(id, destination string, forbidden []string) string {
	label := weeklyRedact(id, forbidden)
	if label != id {
		return label
	}
	decoded, err := url.PathUnescape(destination)
	if destination == "" || err != nil || weeklyRestrictedDraft(decoded, forbidden) || weeklyRestrictedDraft(destination, forbidden) {
		return label
	}
	return fmt.Sprintf("[%s](%s)", label, destination)
}

func (row weeklyReportRow) changeReferences(forbidden []string) string {
	references := make([]string, 0, len(row.Sources))
	for i, id := range row.Sources {
		var destination string
		if i < len(row.Changes) {
			destination = row.Changes[i].SourceURL
		}
		references = append(references, weeklyEvidenceReference(id, destination, forbidden))
	}
	return strings.Join(references, ", ")
}

func (row weeklyReportRow) receiptReferences(forbidden []string) string {
	references := make([]string, 0, len(row.Receipts))
	for _, receipt := range row.Receipts {
		references = append(references, weeklyEvidenceReference(receipt.SourceID, receipt.SourceURL, forbidden))
	}
	return strings.Join(references, ", ")
}

func weeklySourceLinks(row weeklyReportRow, forbidden []string) []string {
	var links []string
	addLink := func(id, url string) {
		if ref := weeklyEvidenceReference(id, url, forbidden); strings.Contains(ref, "](https://") {
			links = append(links, ref)
		}
	}
	for _, change := range row.Changes {
		addLink(change.SourceID, change.SourceURL)
		for _, check := range change.Checks {
			addLink(check.SourceID, check.SourceURL)
		}
	}
	for _, receipt := range row.Receipts {
		addLink(receipt.SourceID, receipt.SourceURL)
	}
	return links
}

func safeWeeklySources(sources, terms []string) []string {
	seen := make(map[string]bool, len(sources))
	var safe []string
	for _, source := range sources {
		ref := weeklyRedact(source, terms)
		if ref != "" && !weeklyRestrictedDraft(ref, terms) && !seen[ref] {
			safe = append(safe, ref)
			seen[ref] = true
		}
	}
	return safe
}
