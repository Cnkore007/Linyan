package legacy

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"html"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
)

type comparisonReview struct {
	store.ArchivedWeeklyReview
}

func (review *comparisonReview) UnmarshalJSON(data []byte) error {
	type wireReview comparisonReview
	return json.Unmarshal(data, (*wireReview)(review), json.RejectUnknownMembers(true))
}

var comparisonScopeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
var comparisonPrivateText = regexp.MustCompile(`(?i)(?:\bfile:|(?:^|[\s"'=(,:])(?:/|~/|\.\./|[a-z]:\\|\\\\)[^\s]|\b(?:bearer|basic)\s+[A-Za-z0-9_+/=.-]{8,}|\b(?:access[_ -]?token|api[_ -]?key|credential|password|secret)\s*[:=]|\bhttps?://)`)

func portableComparisonText(text string) bool {
	if len(text) > 16<<10 {
		return false
	}
	for {
		if comparisonPrivateText.MatchString(text) || len(scanSensitive("", text)) > 0 {
			return false
		}
		decoded := html.UnescapeString(text)
		if unescaped, err := url.PathUnescape(decoded); err == nil {
			decoded = unescaped
		}
		if decoded == text {
			return true
		}
		text = decoded
	}
}

func portableComparisonURL(raw string) bool {
	if raw == "" {
		return true
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" || parsed.ForceQuery || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	return strings.Contains(host, ".") && net.ParseIP(host) == nil && !strings.HasSuffix(host, ".localhost") &&
		!strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".internal") && portableComparisonText(strings.TrimPrefix(parsed.EscapedPath(), "/"))
}

func portableComparisonInputs(task core.Task, in store.WeeklyReviewInputs) (store.WeeklyReviewInputs, bool) {
	project, customer := weekly.ProjectID(task), weekly.CustomerID(task)
	safeText := func(text string) bool {
		return portableComparisonText(text) && !weekly.RestrictedText(text, in.ForbiddenTerms)
	}
	if !comparisonScopeID.MatchString(project) || !safeText(project) || (customer != "" && (!comparisonScopeID.MatchString(customer) || !safeText(customer))) ||
		!weekly.InputsMatchTask(task, &in) || !comparisonInputsMatchPeriod(task, in.Intent) || in.AsOf.IsZero() || (in.TaskRevision != 0 && in.TaskRevision != task.Revision) ||
		!safeText(in.TimeRangeLabel) || (in.Goal != nil && !safeText(*in.Goal)) ||
		slices.ContainsFunc(in.ForbiddenTerms, func(term string) bool { return !portableComparisonText(term) }) {
		return store.WeeklyReviewInputs{}, false
	}
	changes, releases, ok := scheduler.PortableWeeklyEvidence(project, in.RawCommits, in.ReleaseReceipts, in.LocalSourceInput, safeText,
		func(raw string) bool {
			return portableComparisonURL(raw) && !weekly.RestrictedText(raw, in.ForbiddenTerms)
		})
	if !ok {
		return store.WeeklyReviewInputs{}, false
	}
	out := store.WeeklyReviewInputs{Scope: task.Scope, Goal: in.Goal, TaskRevision: in.TaskRevision, AsOf: in.AsOf.UTC(),
		RawCommits: changes, ReleaseReceipts: releases, ForbiddenTerms: in.ForbiddenTerms, TimeRangeLabel: in.TimeRangeLabel, MissingTemplate: in.MissingTemplate}
	if in.Intent != nil {
		if slices.ContainsFunc(in.Intent.AcceptanceCriteria, func(item string) bool { return !safeText(item) }) {
			return store.WeeklyReviewInputs{}, false
		}
		out.Intent = &store.WeeklyIntentSnapshot{ProjectID: project, CustomerID: customer,
			Start: in.Intent.Start.UTC(), End: in.Intent.End.UTC(), TimeZone: in.Intent.TimeZone,
			EndExclusive: in.Intent.EndExclusive, AcceptanceCriteria: in.Intent.AcceptanceCriteria,
			RiskFirst: in.Intent.RiskFirst, ReviewOnly: true}
	}
	return out, true
}

func comparisonInputsMatchPeriod(task core.Task, intent *store.WeeklyIntentSnapshot) bool {
	period := portableTaskPeriod(task)
	if period == nil {
		return intent == nil || (!intent.EndExclusive && (intent.TimeZone == "" || intent.TimeZone == "UTC"))
	}
	return intent != nil && intent.EndExclusive && intent.TimeZone == period.TimeZone &&
		intent.Start.Equal(period.StartAt) && intent.End.Equal(period.EndAt)
}

func exactComparisonArtifact(task core.Task, artifact core.Artifact, review store.ArchivedWeeklyReview) bool {
	return task.Kind == core.TaskKindWeeklyReport && task.ID == review.TaskID && artifact.TaskID == task.ID && artifact.Scope == task.Scope &&
		artifact.ID == review.ArtifactID && artifact.Version > 0 && artifact.Version == review.Version && len(artifact.Sources) > 0 &&
		artifact.ContentSHA256 == review.ContentSHA256 && artifact.ContentSHA256 == fmt.Sprintf("%x", sha256.Sum256([]byte(artifact.Content)))
}

func activeComparisonAdoption(ctx context.Context, st *store.Store, task core.Task, artifact core.Artifact) (bool, error) {
	pins, err := memory.New(st).Adoptions(ctx, task)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(pins, func(pin memory.PinnedRef) bool {
		return pin.ArtifactID == artifact.ID && pin.Version == artifact.Version && pin.ContentSHA256 == artifact.ContentSHA256
	}), nil
}

func verifyPortableComparison(task core.Task, artifact core.Artifact, inputs store.WeeklyReviewInputs, forbidden []string) (core.Evidence, bool) {
	if inputs.Goal != nil {
		task.Goal = *inputs.Goal
	}
	if !weekly.ArtifactTextAllowed(artifact, forbidden) || weekly.RestrictedText(task.Title, forbidden) {
		return core.Evidence{}, false
	}
	evidence, _, err := scheduler.RunBlindVerification(scheduler.BlindReviewInput{
		Task: task, Artifact: artifact, Grant: core.ContextGrant{Role: "reviewer", HideAuthorClaims: true},
		RawCommits: inputs.RawCommits, LocalSourceInput: inputs.LocalSourceInput, ReleaseReceipts: inputs.ReleaseReceipts,
		EvidenceAsOf: inputs.AsOf, ForbiddenTerms: forbidden, TimeRangeLabel: inputs.TimeRangeLabel,
		MissingTemplate: inputs.MissingTemplate, WeeklyIntent: inputs.Intent,
	})
	return evidence, err == nil && evidence.Verdict != "fail"
}

func exportComparisonReviews(ctx context.Context, st *store.Store, artifacts []core.Artifact, tasks []core.Task) ([]comparisonReview, error) {
	byTask := make(map[string]core.Task, len(tasks))
	for _, task := range tasks {
		byTask[task.ID] = task
	}
	var reviews []comparisonReview
	for _, artifact := range artifacts {
		task := byTask[artifact.TaskID]
		review := store.ArchivedWeeklyReview{TaskID: task.ID, ArtifactID: artifact.ID, Version: artifact.Version, ContentSHA256: artifact.ContentSHA256}
		if !exactComparisonArtifact(task, artifact, review) {
			continue
		}
		original, err := st.GetTask(ctx, task.ID)
		if err != nil {
			return nil, err
		}
		if original == nil || weekly.CustomerID(*original) != weekly.CustomerID(task) || (original.Status != core.TaskStatusCompleted &&
			(original.Status != core.TaskStatusPaused || original.ActiveRunID != "")) {
			continue
		}
		adopted, err := activeComparisonAdoption(ctx, st, task, artifact)
		if err != nil {
			return nil, err
		}
		if !adopted {
			continue
		}
		inputs, err := st.GetWeeklyReviewInputs(ctx, artifact.ID)
		if err != nil {
			return nil, err
		}
		if inputs == nil && original.Status == core.TaskStatusPaused {
			inputs, err = st.GetArchivedWeeklyReview(ctx, task.ID, artifact.ID, artifact.Version, artifact.ContentSHA256)
			if err != nil {
				return nil, err
			}
		}
		if inputs == nil {
			continue
		}
		forbidden, err := weekly.ForbiddenTerms(ctx, st, task, inputs)
		if err != nil {
			return nil, err
		}
		frozen := *inputs
		if len(forbidden) != 0 {
			frozen.ForbiddenTerms = forbidden
		}
		portable, ok := portableComparisonInputs(task, frozen)
		if !ok {
			continue
		}
		originalEvidence, originalOK := verifyPortableComparison(task, artifact, *inputs, forbidden)
		portableEvidence, portableOK := verifyPortableComparison(task, artifact, portable, forbidden)
		localProvenance := func(observation string) bool {
			return strings.HasPrefix(observation, "本地来源证据 ") || strings.Contains(observation, " 的本机来源为 ")
		}
		if !originalOK || !portableOK || originalEvidence.Verdict != portableEvidence.Verdict ||
			!slices.Equal(slices.DeleteFunc(originalEvidence.Observations, localProvenance), portableEvidence.Observations) ||
			!slices.Equal(originalEvidence.UnverifiedItems, portableEvidence.UnverifiedItems) || !slices.Equal(originalEvidence.Findings, portableEvidence.Findings) {
			continue
		}
		review.Inputs = portable
		reviews = append(reviews, comparisonReview{review})
	}
	return reviews, nil
}

func validateComparisonReviews(reviews []comparisonReview, artifacts []core.Artifact, tasks []core.Task) error {
	byArtifact := make(map[string]core.Artifact, len(artifacts))
	for _, artifact := range artifacts {
		byArtifact[artifact.ID] = artifact
	}
	byTask := make(map[string]core.Task, len(tasks))
	for _, task := range tasks {
		byTask[task.ID] = task
	}
	seen := make(map[string]bool, len(reviews))
	for _, review := range reviews {
		task, artifact := byTask[review.TaskID], byArtifact[review.ArtifactID]
		if seen[review.ArtifactID] || !exactComparisonArtifact(task, artifact, review.ArchivedWeeklyReview) {
			return fmt.Errorf("legacy: comparison review has an invalid artifact binding")
		}
		portable, ok := portableComparisonInputs(task, review.Inputs)
		if !ok || !reflect.DeepEqual(portable, review.Inputs) {
			return fmt.Errorf("legacy: comparison review is outside the portable evidence format")
		}
		seen[review.ArtifactID] = true
	}
	return nil
}

func importComparisonReviews(ctx context.Context, st *store.Store, reviews []comparisonReview, restoredArtifacts map[string]bool) error {
	for _, review := range reviews {
		if !restoredArtifacts[review.ArtifactID] {
			continue
		}
		task, err := st.GetTask(ctx, review.TaskID)
		if err != nil {
			return err
		}
		if task == nil || task.Status != core.TaskStatusPaused || task.ActiveRunID != "" || !weekly.InputsMatchTask(*task, &review.Inputs) ||
			!comparisonInputsMatchPeriod(*task, review.Inputs.Intent) {
			continue
		}
		artifacts, err := st.ListArtifactsByTask(ctx, task.ID)
		if err != nil {
			return err
		}
		for _, artifact := range artifacts {
			if !exactComparisonArtifact(*task, artifact, review.ArchivedWeeklyReview) {
				continue
			}
			adopted, err := activeComparisonAdoption(ctx, st, *task, artifact)
			if err != nil {
				return err
			}
			if !adopted {
				continue
			}
			forbidden, err := weekly.ForbiddenTerms(ctx, st, *task, &review.Inputs)
			if err != nil {
				return err
			}
			if _, verified := verifyPortableComparison(*task, artifact, review.Inputs, forbidden); !verified {
				continue
			}
			if err := st.InsertArchivedWeeklyReview(ctx, review.ArchivedWeeklyReview); err != nil {
				return err
			}
			break
		}
	}
	return nil
}
