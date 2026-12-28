package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

const (
	maxSpokenSentences     = 64
	maxSpokenSentenceRunes = 48
)

var errVoiceArtifactUnavailable = errors.New("当前稿件或其核验结果已变化，请在工作台查看。")

type voiceArtifactRef struct {
	taskID     string
	revision   int
	artifactID string
	version    int
	digest     string
}

func (s *Server) handleVoicePlayback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireHostLocalRequest(w, r) {
		return
	}
	if w.Header().Get("X-Linyan-Desktop-Authenticated") != "1" {
		writeErr(w, http.StatusForbidden, "朗读需要已认证的桌面客户端。")
		return
	}
	query := r.URL.Query()
	revision, revErr := strconv.Atoi(query.Get("task_revision"))
	version, versionErr := strconv.Atoi(query.Get("artifact_version"))
	index, indexErr := strconv.Atoi(query.Get("sentence"))
	digest := query.Get("content_sha256")
	artifactID := query.Get("artifact_id")
	if revErr != nil || revision < 1 || versionErr != nil || version < 1 || indexErr != nil || index < 0 ||
		index > maxSpokenSentences || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" || artifactID == "" {
		writeErr(w, http.StatusBadRequest, "朗读需要指定稿件及其当前版本。")
		return
	}
	ref := voiceArtifactRef{taskID: r.PathValue("id"), revision: revision, artifactID: artifactID, version: version, digest: digest}
	var sentences []string
	err := s.store.Transaction(r.Context(), func(tx *store.Store) error {
		artifact, err := currentSpokenArtifact(r.Context(), tx, ref)
		if err != nil {
			return err
		}
		sentences = spokenSentences(artifact.Content)
		return nil
	})
	if err != nil {
		if errors.Is(err, errVoiceArtifactUnavailable) {
			writeErr(w, http.StatusConflict, errVoiceArtifactUnavailable.Error())
		} else {
			writeErr(w, http.StatusServiceUnavailable, "暂时无法核对朗读稿件。")
		}
		return
	}
	if len(sentences) == 0 {
		writeErr(w, http.StatusUnprocessableEntity, "当前稿件请在屏幕上查看。")
		return
	}
	if index >= len(sentences) {
		writeJSON(w, http.StatusOK, map[string]bool{"done": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": sentences[index]})
}

func currentSpokenArtifact(ctx context.Context, db *store.Store, ref voiceArtifactRef) (core.Artifact, error) {
	task, err := db.GetTask(ctx, ref.taskID)
	if err != nil {
		return core.Artifact{}, err
	}
	if task == nil || task.Revision != ref.revision || task.ActiveRunID == "" ||
		(task.Status != core.TaskStatusCompleted && task.Status != core.TaskStatusWaitingUser) {
		return core.Artifact{}, errVoiceArtifactUnavailable
	}
	runs, err := db.ListRunsByTask(ctx, task.ID)
	if err != nil {
		return core.Artifact{}, err
	}
	currentRun := false
	for _, run := range runs {
		if run.ID == task.ActiveRunID && run.TaskRevision == task.Revision &&
			(run.Status == core.TaskStatusCompleted || run.Status == core.TaskStatusWaitingUser) {
			currentRun = true
			break
		}
	}
	if !currentRun {
		return core.Artifact{}, errVoiceArtifactUnavailable
	}
	artifacts, err := db.ListArtifactsByTask(ctx, task.ID)
	if err != nil {
		return core.Artifact{}, err
	}
	for _, artifact := range artifacts {
		if artifact.RunID != task.ActiveRunID || artifact.Kind != "markdown_draft" {
			continue
		}
		// The newest draft of the active run is authoritative.
		if artifact.ID != ref.artifactID || artifact.Scope != task.Scope || artifact.Version != ref.version ||
			artifact.ContentSHA256 != ref.digest || len(artifact.Content) > 64*1024 {
			break
		}
		sum := sha256.Sum256([]byte(artifact.Content))
		if hex.EncodeToString(sum[:]) != ref.digest {
			break
		}
		eligible, err := hasCurrentVoiceEvidence(ctx, db, artifact)
		if err != nil {
			return core.Artifact{}, err
		}
		if !eligible {
			break
		}
		if task.Kind == core.TaskKindWeeklyReport {
			allowed, err := scheduler.WeeklyOutputAllowed(ctx, db, *task, artifact)
			if err != nil {
				return core.Artifact{}, err
			}
			if !allowed {
				break
			}
		} else {
			terms, err := weekly.ForbiddenTerms(ctx, db, *task, nil)
			if err != nil {
				return core.Artifact{}, err
			}
			if !weekly.ArtifactTextAllowed(artifact, terms) {
				break
			}
		}
		return artifact, nil
	}
	return core.Artifact{}, errVoiceArtifactUnavailable
}

func hasCurrentVoiceEvidence(ctx context.Context, db *store.Store, artifact core.Artifact) (bool, error) {
	evidence, err := db.ListEvidencesByTask(ctx, artifact.TaskID)
	if err != nil {
		return false, err
	}
	for _, entry := range evidence {
		if entry.ArtifactID != artifact.ID || entry.ArtifactVersion != artifact.Version ||
			entry.RunID != artifact.RunID || entry.ArtifactContentSHA256 != artifact.ContentSHA256 {
			continue
		}
		if !entry.IndependentReview || entry.Verdict != "pass" || len(entry.UnverifiedItems) > 0 || entry.InputDigest == "" {
			return false, nil
		}
		for _, finding := range entry.Findings {
			if finding.Severity != "info" {
				return false, nil
			}
		}
		return true, nil
	}
	return false, nil
}

// Matcha pronunciation is verified for a small plain-text subset only. Keep
// markup, technical tokens, numeric tokens and ambiguous lines on screen.
func spokenSentences(content string) []string {
	var sentences []string
	var fence byte
	for raw := range strings.SplitSeq(content, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			if fence == 0 {
				fence = line[0]
			} else if line[0] == fence {
				fence = 0
			}
			continue
		}
		if fence != 0 || strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t") {
			continue
		}
		for _, prefix := range []string{"- ", "* ", "+ "} {
			if after, ok := strings.CutPrefix(line, prefix); ok {
				line = after
				break
			}
		}
		if line == "" || lineHasUncertainSpeech(line) {
			continue
		}
		start := 0
		for i, r := range line {
			if !strings.ContainsRune("。！？", r) {
				continue
			}
			end := i + utf8.RuneLen(r)
			sentence := strings.TrimSpace(line[start:end])
			start = end
			if length := utf8.RuneCountInString(sentence); length < 5 || length > maxSpokenSentenceRunes {
				continue
			}
			sentences = append(sentences, sentence)
			if len(sentences) == maxSpokenSentences {
				return sentences
			}
		}
	}
	return sentences
}

func lineHasUncertainSpeech(line string) bool {
	for _, phrase := range []string{"待确认", "待验证", "待核对", "待补充", "未确认", "未知", "可能", "推测", "预计", "或许", "尚待", "据称"} {
		if strings.Contains(line, phrase) {
			return true
		}
	}
	for _, r := range line {
		if !unicode.Is(unicode.Han, r) && !strings.ContainsRune(" ，。！？；、：", r) {
			return true
		}
	}
	return false
}
