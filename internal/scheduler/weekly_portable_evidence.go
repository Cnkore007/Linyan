package scheduler

import (
	"encoding/json/v2"
	"strings"
)

// PortableWeeklyEvidence extracts typed evidence from a frozen review. Local
// references only identify evidence records and never appear in the result.
func PortableWeeklyEvidence(project string, commits, receipts, local []string, safeText, safeURL func(string) bool) ([]string, []string, bool) {
	var changes, releases []string
	addChange := func(raw string) bool {
		change, ok := readWeeklyChange(raw)
		if !ok || change.ProjectID != project {
			return true
		}
		if !safeText(change.Summary) || !safeText(change.SourceID) || !safeText(change.Version) || !safeText(change.Head) || !safeURL(change.SourceURL) {
			return false
		}
		for _, check := range change.Checks {
			if !safeText(check.SourceID) || !safeText(check.Name) || !safeText(check.SHA) || !safeURL(check.SourceURL) {
				return false
			}
		}
		encoded, err := json.Marshal(change)
		if err != nil {
			return false
		}
		changes = append(changes, string(encoded))
		return true
	}
	addReceipt := func(raw string) bool {
		receipt, ok := readWeeklyReceipt(raw)
		if !ok || receipt.ProjectID != project {
			return true
		}
		if !safeText(receipt.SourceID) || !safeText(receipt.Environment) || !safeText(receipt.Revokes) || !safeURL(receipt.SourceURL) {
			return false
		}
		for _, cover := range receipt.Covers {
			if !safeText(cover.SourceID) || !safeText(cover.Version) {
				return false
			}
		}
		encoded, err := json.Marshal(receipt)
		if err != nil {
			return false
		}
		releases = append(releases, string(encoded))
		return true
	}
	for _, raw := range commits {
		if !addChange(raw) {
			return nil, nil, false
		}
	}
	for _, raw := range receipts {
		if !addReceipt(raw) {
			return nil, nil, false
		}
	}
	for _, entry := range local {
		ref, raw, ok := strings.Cut(entry, "\n")
		if !ok {
			continue
		}
		switch {
		case strings.HasSuffix(ref, weeklyChangeSuffix):
			if !addChange(raw) {
				return nil, nil, false
			}
		case strings.HasSuffix(ref, weeklyReleaseSuffix):
			if !addReceipt(raw) {
				return nil, nil, false
			}
		}
	}
	return changes, releases, len(changes) > 0
}
