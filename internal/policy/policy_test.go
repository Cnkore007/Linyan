package policy

import (
	"errors"
	"testing"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
)

func TestResolveEffectivePolicyStricterWins(t *testing.T) {
	personal := core.Policy{
		Scope:            string(core.ScopePersonal),
		AllowUpload:      true,
		AllowPaidCall:    true,
		AllowDownload:    true,
		LocalOnly:        false,
		BudgetCapCents:   1000,
		ForbiddenActions: []string{"send_email"},
		ForbiddenTerms:   []string{"INTERNAL_ALPHA"},
		PreferOrder:      []string{"local_first"},
	}
	project := core.Policy{
		Scope:            "project:qinghe",
		AllowUpload:      false,
		AllowPaidCall:    true,
		AllowDownload:    true,
		LocalOnly:        true,
		BudgetCapCents:   200,
		ForbiddenActions: []string{"publish"},
		ForbiddenTerms:   []string{"SECRET_CODENAME"},
	}
	// Task attempts to relax boundaries and override preference.
	// Restrictions must NOT relax, while PreferOrder may override.
	task := core.Policy{
		Scope:          "task:t1",
		AllowUpload:    true,
		AllowPaidCall:  true,
		AllowDownload:  false,
		LocalOnly:      false,
		BudgetCapCents: 5000,
		PreferOrder:    []string{"rust_only"},
	}

	eff := ResolveEffectivePolicy([]core.Policy{task, personal, project})

	if !eff.LocalOnly {
		t.Fatalf("expected LocalOnly=true (stricter wins)")
	}
	if eff.AllowUpload {
		t.Fatalf("expected AllowUpload=false (stricter wins)")
	}
	if !eff.AllowPaidCall {
		t.Fatalf("expected AllowPaidCall=true")
	}
	if eff.AllowDownload {
		t.Fatalf("expected AllowDownload=false (stricter wins)")
	}
	if eff.BudgetCapCents != 200 {
		t.Fatalf("expected BudgetCapCents=200, got %d", eff.BudgetCapCents)
	}
	if len(eff.ForbiddenActions) != 2 || eff.ForbiddenActions[0] != "publish" || eff.ForbiddenActions[1] != "send_email" {
		t.Fatalf("unexpected ForbiddenActions: %v", eff.ForbiddenActions)
	}
	if len(eff.ForbiddenTerms) != 2 {
		t.Fatalf("unexpected ForbiddenTerms: %v", eff.ForbiddenTerms)
	}
	if len(eff.PreferOrder) != 1 || eff.PreferOrder[0] != "rust_only" {
		t.Fatalf("expected task-level PreferOrder override, got %v", eff.PreferOrder)
	}
}

func TestAuthorizeActionEnforcesAllBoundaries(t *testing.T) {
	now := time.Now().UTC()
	eff := core.Policy{
		LocalOnly:        true,
		AllowUpload:      false,
		AllowPaidCall:    false,
		AllowDownload:    false,
		BudgetCapCents:   0,
		ForbiddenActions: []string{"send_email"},
	}
	grant := core.ContextGrant{
		ID:             "g1",
		TaskID:         "t1",
		RunID:          "r1",
		TaskRevision:   2,
		AllowedActions: []string{"draft_report", "send_email", "upload_file", "call_paid_api", "download_model"},
	}

	// Valid local action succeeds.
	if err := AuthorizeAction(eff, grant, 2, "draft_report", false, false, false, 0, now); err != nil {
		t.Fatalf("expected draft_report allowed, got %v", err)
	}

	// Stale revision rejected.
	if err := AuthorizeAction(eff, grant, 3, "draft_report", false, false, false, 0, now); !errors.Is(err, ErrStaleTaskRevision) {
		t.Fatalf("expected ErrStaleTaskRevision, got %v", err)
	}

	// Forbidden action rejected even if listed in grant.AllowedActions.
	if err := AuthorizeAction(eff, grant, 2, "send_email", false, false, false, 0, now); !errors.Is(err, ErrActionForbidden) {
		t.Fatalf("expected ErrActionForbidden, got %v", err)
	}

	// Unlisted action rejected.
	if err := AuthorizeAction(eff, grant, 2, "publish", false, false, false, 0, now); !errors.Is(err, ErrActionNotGranted) {
		t.Fatalf("expected ErrActionNotGranted, got %v", err)
	}

	// Separate upload, paid, download gates.
	if err := AuthorizeAction(eff, grant, 2, "upload_file", true, false, false, 0, now); !errors.Is(err, ErrUploadDenied) {
		t.Fatalf("expected ErrUploadDenied, got %v", err)
	}
	if err := AuthorizeAction(eff, grant, 2, "call_paid_api", false, true, false, 50, now); !errors.Is(err, ErrPaidCallDenied) {
		t.Fatalf("expected ErrPaidCallDenied, got %v", err)
	}
	if err := AuthorizeAction(eff, grant, 2, "download_model", false, false, true, 0, now); !errors.Is(err, ErrDownloadDenied) {
		t.Fatalf("expected ErrDownloadDenied, got %v", err)
	}

	// Budget exceeded check when paid calls are allowed.
	eff.AllowPaidCall = true
	eff.BudgetCapCents = 100
	if err := AuthorizeAction(eff, grant, 2, "call_paid_api", false, true, false, 150, now); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v", err)
	}

	// Revoked grant rejected.
	grant.RevokedAt = &now
	if err := AuthorizeAction(eff, grant, 2, "draft_report", false, false, false, 0, now); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("expected ErrGrantRevoked, got %v", err)
	}
}

func TestCanReplayActionAndReviewerGrant(t *testing.T) {
	for _, st := range []core.ActionState{core.ActionSubmitted, core.ActionCompleted, core.ActionUnknown, core.ActionCancelled, core.ActionInvalidated} {
		a := core.Action{State: st, Replayable: true}
		if CanReplayAction(a) {
			t.Fatalf("state %s must never be replayable", st)
		}
	}

	task := core.Task{ID: "t1", Scope: "project:qinghe", Revision: 4}
	rg := BuildReviewerGrant(task, "rev-1", []string{"art-1"}, time.Now().UTC())
	if !rg.HideAuthorClaims || rg.Role != "reviewer" {
		t.Fatalf("expected blind reviewer grant, got %+v", rg)
	}
	eff := DefaultPersonalPolicy()
	if err := AuthorizeAction(eff, rg, 4, "send_email", false, false, false, 0, time.Now().UTC()); err == nil {
		t.Fatalf("reviewer must never hold send_email permission")
	}
}
