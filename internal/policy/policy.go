package policy

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

var (
	ErrGrantRevoked      = errors.New("policy: context grant has been revoked")
	ErrGrantExpired      = errors.New("policy: context grant has expired")
	ErrStaleTaskRevision = errors.New("policy: grant task revision is stale")
	ErrActionForbidden   = errors.New("policy: action is forbidden by effective policy")
	ErrActionNotGranted  = errors.New("policy: action is not included in context grant")
	ErrUploadDenied      = errors.New("policy: upload is denied by local-only or upload boundary")
	ErrPaidCallDenied    = errors.New("policy: paid call is denied by effective policy")
	ErrDownloadDenied    = errors.New("policy: download is denied by effective policy")
	ErrBudgetExceeded    = errors.New("policy: estimated cost exceeds budget cap")
)

// DefaultPersonalPolicy returns Linyan's safe baseline policy: local-first, zero unapproved spend.
func DefaultPersonalPolicy() core.Policy {
	return core.Policy{
		ID:               "policy-personal-default",
		Scope:            string(core.ScopePersonal),
		Version:          1,
		AllowUpload:      false,
		AllowPaidCall:    false,
		AllowDownload:    false,
		LocalOnly:        true,
		BudgetCapCents:   0,
		ForbiddenActions: []string{},
		ForbiddenTerms:   []string{},
		PreferOrder:      []string{},
		UpdatedAt:        time.Now().UTC(),
	}
}

// ResolveEffectivePolicy merges policies from broadest (personal) to narrowest (task).
// Security, outbound, and budget constraints always apply the STRICTER boundary.
// Task-level PreferOrder may override broader preferences without relaxing any restriction.
func ResolveEffectivePolicy(policies []core.Policy) core.Policy {
	if len(policies) == 0 {
		return DefaultPersonalPolicy()
	}

	sorted := make([]core.Policy, len(policies))
	copy(sorted, policies)
	sort.SliceStable(sorted, func(i, j int) bool {
		return core.ScopeLevel(sorted[i].Scope) < core.ScopeLevel(sorted[j].Scope)
	})

	eff := core.Policy{
		ID:               "effective",
		Scope:            sorted[len(sorted)-1].Scope,
		Version:          sorted[len(sorted)-1].Version,
		AllowUpload:      true,
		AllowPaidCall:    true,
		AllowDownload:    true,
		LocalOnly:        false,
		BudgetCapCents:   -1,
		ForbiddenActions: nil,
		ForbiddenTerms:   nil,
		PreferOrder:      nil,
		UpdatedAt:        time.Now().UTC(),
	}

	actionSet := make(map[string]struct{})
	termSet := make(map[string]struct{})

	for _, p := range sorted {
		eff.AllowUpload = eff.AllowUpload && p.AllowUpload
		eff.AllowPaidCall = eff.AllowPaidCall && p.AllowPaidCall
		eff.AllowDownload = eff.AllowDownload && p.AllowDownload
		eff.LocalOnly = eff.LocalOnly || p.LocalOnly
		if p.BudgetCapCents >= 0 {
			if eff.BudgetCapCents < 0 || p.BudgetCapCents < eff.BudgetCapCents {
				eff.BudgetCapCents = p.BudgetCapCents
			}
		}
		for _, a := range p.ForbiddenActions {
			if a != "" {
				actionSet[a] = struct{}{}
			}
		}
		for _, t := range p.ForbiddenTerms {
			if t != "" {
				termSet[t] = struct{}{}
			}
		}
		if len(p.PreferOrder) > 0 {
			eff.PreferOrder = append([]string(nil), p.PreferOrder...)
		}
	}

	if eff.LocalOnly {
		eff.AllowUpload = false
	}
	if eff.BudgetCapCents < 0 {
		eff.BudgetCapCents = 0
	}

	for a := range actionSet {
		eff.ForbiddenActions = append(eff.ForbiddenActions, a)
	}
	sort.Strings(eff.ForbiddenActions)

	for t := range termSet {
		eff.ForbiddenTerms = append(eff.ForbiddenTerms, t)
	}
	sort.Strings(eff.ForbiddenTerms)

	return eff
}

// AuthorizeAction verifies whether an action may be executed under the effective policy and grant.
func AuthorizeAction(
	eff core.Policy,
	grant core.ContextGrant,
	taskRevision int,
	actionName string,
	isUpload, isPaid, isDownload bool,
	estimatedCostCents int64,
	now time.Time,
) error {
	if grant.RevokedAt != nil {
		return ErrGrantRevoked
	}
	if grant.ExpiresAt != nil && now.After(*grant.ExpiresAt) {
		return ErrGrantExpired
	}
	if grant.TaskRevision != taskRevision {
		return fmt.Errorf("%w: grant=%d current=%d", ErrStaleTaskRevision, grant.TaskRevision, taskRevision)
	}

	if containsString(eff.ForbiddenActions, actionName) || containsString(grant.DeniedActions, actionName) {
		return fmt.Errorf("%w: %s", ErrActionForbidden, actionName)
	}
	if !containsString(grant.AllowedActions, actionName) {
		return fmt.Errorf("%w: %s", ErrActionNotGranted, actionName)
	}

	if isUpload && (eff.LocalOnly || !eff.AllowUpload) {
		return ErrUploadDenied
	}
	if isDownload && !eff.AllowDownload {
		return ErrDownloadDenied
	}
	if isPaid {
		if !eff.AllowPaidCall {
			return ErrPaidCallDenied
		}
		if estimatedCostCents > eff.BudgetCapCents {
			return fmt.Errorf("%w: need=%d cap=%d", ErrBudgetExceeded, estimatedCostCents, eff.BudgetCapCents)
		}
	}
	return nil
}

// BuildReviewerGrant creates a read-only, blind grant for independent verification.
// Reviewers never receive author claims or write/send/publish actions.
func BuildReviewerGrant(task core.Task, runID string, artifactIDs []string, now time.Time) core.ContextGrant {
	exp := now.Add(30 * time.Minute)
	return core.ContextGrant{
		ID:                 fmt.Sprintf("grant-review-%s-%s", task.ID, runID),
		TaskID:             task.ID,
		RunID:              runID,
		TaskRevision:       task.Revision,
		Role:               "reviewer",
		AllowedScopes:      []string{task.Scope},
		AllowedArtifactIDs: append([]string(nil), artifactIDs...),
		AllowedActions:     []string{"read_artifact", "read_evidence", "verify"},
		DeniedActions:      []string{"send_email", "publish", "pay", "write_artifact", "merge", "delete"},
		HideAuthorClaims:   true,
		ExpiresAt:          &exp,
	}
}

// CanReplayAction returns false for any action already submitted, completed, or with unknown outcome.
func CanReplayAction(a core.Action) bool {
	switch a.State {
	case core.ActionSubmitted, core.ActionCompleted, core.ActionUnknown:
		return false
	case core.ActionCancelled, core.ActionInvalidated:
		return false
	default:
		return a.Replayable
	}
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
