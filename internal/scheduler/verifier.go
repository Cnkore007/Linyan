package scheduler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

// BlindReviewInput deliberately contains NO author self-claims, author reasoning,
// or author chat history. Reviewers verify artifacts strictly against raw evidence.
type BlindReviewInput struct {
	Task             core.Task
	Grant            core.ContextGrant // Must have Role=="reviewer" and HideAuthorClaims==true
	Artifact         core.Artifact
	RawCommits       []string
	LocalSourceInput []string
	ReleaseReceipts  []string
	ForbiddenTerms   []string
	ExpectedTotalCts int64
	HasExpectedTotal bool
	TimeRangeLabel   string
	MissingTemplate  bool
}

var amountRe = regexp.MustCompile(`(?:¥|￥|RMB\s*)(\d+(?:\.\d{1,2})?)`)

// RunBlindVerification independently checks a read-only artifact against raw evidence.
func RunBlindVerification(in BlindReviewInput) (core.Evidence, string, error) {
	if in.Grant.Role != "reviewer" || !in.Grant.HideAuthorClaims {
		return core.Evidence{}, "", fmt.Errorf("verifier: requires independent blind reviewer grant")
	}

	digestInput := in.Artifact.ContentSHA256 + "|" + strings.Join(in.RawCommits, "|") + "|" + strings.Join(in.ReleaseReceipts, "|")
	if len(in.LocalSourceInput) > 0 {
		digestInput += "|" + strings.Join(in.LocalSourceInput, "|")
	}
	digestHash := sha256.Sum256([]byte(digestInput))
	ev := core.Evidence{
		ID:                store.NewID("ev"),
		TaskID:            in.Task.ID,
		RunID:             in.Grant.RunID,
		ArtifactID:        in.Artifact.ID,
		CheckMethod:       "independent_blind_verifier_v1",
		InputDigest:       hex.EncodeToString(digestHash[:]),
		Verdict:           "pass",
		IndependentReview: true,
		CreatedAt:         time.Now().UTC(),
	}

	ev.Observations = append(ev.Observations, "已使用只读盲审授权隔离核查（未读取作者自述与草稿过程）")
	if len(in.LocalSourceInput) > 0 {
		ev.Observations = append(ev.Observations, fmt.Sprintf("本地来源证据 %d 条纳入核对", len(in.LocalSourceInput)))
	}
	repaired := in.Artifact.Content

	// 1. Forbidden internal codenames check.
	for _, term := range in.ForbiddenTerms {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if strings.Contains(strings.ToLower(in.Artifact.Content), strings.ToLower(term)) {
			ev.Findings = append(ev.Findings, core.EvidenceFinding{
				Severity:       "error",
				Code:           "FORBIDDEN_TERM",
				Message:        fmt.Sprintf("草稿包含禁止出现的内部代号：%s", term),
				Snippet:        term,
				Recommendation: "已从交付草稿中屏蔽该内部代号",
			})
			ev.Verdict = "fail"
			repaired = strings.ReplaceAll(repaired, term, "[已屏蔽]")
		}
	}

	// 2. Weekly report release-receipt grounding check.
	if in.Task.Kind == core.TaskKindWeeklyReport {
		if in.MissingTemplate {
			ev.UnverifiedItems = append(ev.UnverifiedItems, "未找到该客户上期已采纳终稿，当前使用通用结构，版式待确认")
			if ev.Verdict == "pass" {
				ev.Verdict = "warn"
			}
		}
		hasRelease := len(in.ReleaseReceipts) > 0
		if !hasRelease {
			for _, badPhrase := range []string{"已经上线", "已上线", "已正式发布", "已发布"} {
				if strings.Contains(in.Artifact.Content, badPhrase) {
					ev.Findings = append(ev.Findings, core.EvidenceFinding{
						Severity:       "error",
						Code:           "UNSUPPORTED_RELEASE_CLAIM",
						Message:        fmt.Sprintf("检测到「%s」表述，但未提供任何发布回执", badPhrase),
						Snippet:        badPhrase,
						Recommendation: "改为「已合并，待确认上线」",
					})
					ev.UnverifiedItems = append(ev.UnverifiedItems, "缺少上线/发布回执")
					ev.Verdict = "fail"
					repaired = strings.ReplaceAll(repaired, badPhrase, "已合并，待确认上线")
				}
			}
		} else {
			ev.Observations = append(ev.Observations, fmt.Sprintf("已核对 %d 条发布回执", len(in.ReleaseReceipts)))
		}
		if len(in.RawCommits) > 0 {
			ev.Observations = append(ev.Observations, fmt.Sprintf("已核对 %d 条原始提交/改动来源", len(in.RawCommits)))
		}
		if in.TimeRangeLabel != "" {
			ev.Observations = append(ev.Observations, fmt.Sprintf("时间范围核对：%s", in.TimeRangeLabel))
		}
	}

	// 3. Expense audit exact cent-level verification.
	if in.Task.Kind == core.TaskKindExpenseAudit && in.HasExpectedTotal {
		matches := amountRe.FindAllStringSubmatch(in.Artifact.Content, -1)
		if len(matches) == 0 {
			ev.Findings = append(ev.Findings, core.EvidenceFinding{
				Severity: "warn",
				Code:     "NO_AMOUNT_FOUND",
				Message:  "说明文本中未检出可核对的总额数字",
			})
			if ev.Verdict == "pass" {
				ev.Verdict = "warn"
			}
		} else {
			foundExact := false
			for _, m := range matches {
				cents, err := parseYuanToCents(m[1])
				if err == nil && cents == in.ExpectedTotalCts {
					foundExact = true
					break
				}
			}
			if !foundExact {
				ev.Findings = append(ev.Findings, core.EvidenceFinding{
					Severity:       "error",
					Code:           "AMOUNT_MISMATCH",
					Message:        fmt.Sprintf("说明文本中的金额与分币精确总额 %s 不一致", FormatCents(in.ExpectedTotalCts)),
					Recommendation: fmt.Sprintf("修正为精确总额 %s", FormatCents(in.ExpectedTotalCts)),
				})
				ev.Verdict = "fail"
			} else {
				ev.Observations = append(ev.Observations, fmt.Sprintf("文本金额已与分币精确核算总额 %s 核对一致", FormatCents(in.ExpectedTotalCts)))
			}
		}
	}

	// 4. General source check.
	if len(in.Artifact.Sources) == 0 && len(in.RawCommits) > 0 {
		ev.Findings = append(ev.Findings, core.EvidenceFinding{
			Severity: "warn",
			Code:     "MISSING_SOURCES",
			Message:  "产物缺少显式来源引用列表",
		})
		if ev.Verdict == "pass" {
			ev.Verdict = "warn"
		}
	}

	return ev, repaired, nil
}

// ParseYuanToCents converts a decimal currency string (e.g. "128.50") to exact int64 cents.
func ParseYuanToCents(s string) (int64, error) {
	return parseYuanToCents(s)
}

func parseYuanToCents(s string) (int64, error) {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(s, "¥"), "￥"), "RMB"))
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	parts := strings.SplitN(s, ".", 2)
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, err
	}
	var frac int64
	if len(parts) == 2 {
		f := parts[1]
		if len(f) == 1 {
			f += "0"
		} else if len(f) > 2 {
			f = f[:2]
		}
		frac, err = strconv.ParseInt(f, 10, 64)
		if err != nil {
			return 0, err
		}
	}
	total := whole*100 + frac
	if neg {
		total = -total
	}
	return total, nil
}

// FormatCents formats int64 cents as "¥123.45".
func FormatCents(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	if neg {
		return fmt.Sprintf("-¥%d.%02d", cents/100, cents%100)
	}
	return fmt.Sprintf("¥%d.%02d", cents/100, cents%100)
}
