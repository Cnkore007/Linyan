package sect

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

var (
	ErrInsufficientQuota = errors.New("sect: insufficient remaining quota in pool")
	ErrQuotaUnknown      = errors.New("sect: remaining quota is unknown; cannot safely reserve")
)

type EntryType string

const (
	EntryWebOnly EntryType = "web_only"
	EntryAPI     EntryType = "api"
	EntryLocal   EntryType = "local"
)

type VerificationState string

const (
	VerifyVerifiedLive  VerificationState = "verified_live"
	VerifyUserConfirmed VerificationState = "user_confirmed"
	VerifyPlanInferred  VerificationState = "plan_inferred"
	VerifyUnknown       VerificationState = "unknown"
	VerifyExpired       VerificationState = "expired"
)

// Entitlement represents one verified or inferred account/subscription capability.
// RemainingUnits == nil explicitly encodes UNKNOWN balance (never fabricated as 0 or unlimited).
type Entitlement struct {
	ID                string            `json:"id"`
	Provider          string            `json:"provider"`
	Product           string            `json:"product"`
	PlanName          string            `json:"plan_name"`
	EntryType         EntryType         `json:"entry_type"`
	VerificationState VerificationState `json:"verification_state"`
	BillingEntity     string            `json:"billing_entity"` // "personal" or "company"
	PaymentModel      string            `json:"payment_model"`  // "prepaid", "postpaid", "included"
	PrepaidActive     bool              `json:"prepaid_active"`
	QuotaPoolID       string            `json:"quota_pool_id"`
	RemainingUnits    *int64            `json:"remaining_units"`
	UnitName          string            `json:"unit_name"`
	ExpiresAt         *time.Time        `json:"expires_at,omitempty"`
	EvidenceAt        time.Time         `json:"evidence_at"`
	Source            string            `json:"source,omitempty"`
	FetchedAt         *time.Time        `json:"fetched_at,omitempty"`
	EffectiveAt       *time.Time        `json:"effective_at,omitempty"`
	EvidenceMeta      map[string]string `json:"evidence_meta,omitempty"`
	Notes             string            `json:"notes,omitempty"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

// RouteRequest asks 宗门 to evaluate eligible entitlements for a task.
type RouteRequest struct {
	BillingEntity    string `json:"billing_entity"`
	AllowUpload      bool   `json:"allow_upload"`
	BudgetCapCents   int64  `json:"budget_cap_cents"` // 0 = strictly zero extra cash spend
	EstimatedUnits   int64  `json:"estimated_units"`
	RequireAPI       bool   `json:"require_api"`
	RequireZeroSpend bool   `json:"require_zero_spend"`
}

// Ledger manages entitlements and atomic quota reservations to prevent overspend.
type Ledger struct {
	store *store.Store
}

func NewLedger(st *store.Store) *Ledger {
	return &Ledger{store: st}
}

func (l *Ledger) UpsertEntitlement(ctx context.Context, e Entitlement) error {
	now := time.Now().UTC()
	if e.EvidenceAt.IsZero() {
		e.EvidenceAt = now
	}
	e.UpdatedAt = now
	if e.ID == "" {
		e.ID = store.NewID("ent")
	}
	var rem sql.NullInt64
	if e.RemainingUnits != nil {
		rem = sql.NullInt64{Int64: *e.RemainingUnits, Valid: true}
	}
	var exp sql.NullString
	if e.ExpiresAt != nil {
		exp = sql.NullString{String: e.ExpiresAt.UTC().Format(time.RFC3339Nano), Valid: true}
	}
	var fetched sql.NullString
	if e.FetchedAt != nil {
		fetched = sql.NullString{String: e.FetchedAt.UTC().Format(time.RFC3339Nano), Valid: true}
	}
	var effective sql.NullString
	if e.EffectiveAt != nil {
		effective = sql.NullString{String: e.EffectiveAt.UTC().Format(time.RFC3339Nano), Valid: true}
	}
	metaJSON := "{}"
	if len(e.EvidenceMeta) > 0 {
		if b, err := json.Marshal(e.EvidenceMeta); err == nil {
			metaJSON = string(b)
		}
	}
	prepaid := 0
	if e.PrepaidActive {
		prepaid = 1
	}
	_, err := l.store.DB().ExecContext(ctx, `
		INSERT INTO entitlements(id, provider, product, plan_name, entry_type, verification_state,
			billing_entity, payment_model, prepaid_active, quota_pool_id, remaining_units, unit_name,
			expires_at, evidence_at, source, fetched_at, effective_at, evidence_meta_json, notes, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			provider=excluded.provider, product=excluded.product, plan_name=excluded.plan_name,
			entry_type=excluded.entry_type, verification_state=excluded.verification_state,
			billing_entity=excluded.billing_entity, payment_model=excluded.payment_model,
			prepaid_active=excluded.prepaid_active, quota_pool_id=excluded.quota_pool_id,
			remaining_units=excluded.remaining_units, unit_name=excluded.unit_name,
			expires_at=excluded.expires_at, evidence_at=excluded.evidence_at,
			source=excluded.source, fetched_at=excluded.fetched_at,
			effective_at=excluded.effective_at, evidence_meta_json=excluded.evidence_meta_json,
			notes=excluded.notes, updated_at=excluded.updated_at`,
		e.ID, e.Provider, e.Product, e.PlanName, string(e.EntryType), string(e.VerificationState),
		e.BillingEntity, e.PaymentModel, prepaid, e.QuotaPoolID, rem, e.UnitName,
		exp, e.EvidenceAt.Format(time.RFC3339Nano),
		e.Source, fetched, effective, metaJSON,
		e.Notes, e.UpdatedAt.Format(time.RFC3339Nano),
	)
	return err
}

func (l *Ledger) ListEntitlements(ctx context.Context) ([]Entitlement, error) {
	rows, err := l.store.DB().QueryContext(ctx, `
		SELECT id, provider, product, plan_name, entry_type, verification_state,
			billing_entity, payment_model, prepaid_active, quota_pool_id, remaining_units, unit_name,
			expires_at, evidence_at, source, fetched_at, effective_at, evidence_meta_json, notes, updated_at
		FROM entitlements ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entitlement
	for rows.Next() {
		var e Entitlement
		var et, vs, evAt, metaJSON, upd string
		var prepaid int
		var rem sql.NullInt64
		var exp, fetched, effective sql.NullString
		if err := rows.Scan(&e.ID, &e.Provider, &e.Product, &e.PlanName, &et, &vs,
			&e.BillingEntity, &e.PaymentModel, &prepaid, &e.QuotaPoolID, &rem, &e.UnitName,
			&exp, &evAt, &e.Source, &fetched, &effective, &metaJSON, &e.Notes, &upd); err != nil {
			return nil, err
		}
		e.EntryType = EntryType(et)
		e.VerificationState = VerificationState(vs)
		e.PrepaidActive = prepaid != 0
		if rem.Valid {
			v := rem.Int64
			e.RemainingUnits = &v
		}
		if exp.Valid && exp.String != "" {
			t, _ := time.Parse(time.RFC3339Nano, exp.String)
			e.ExpiresAt = &t
		}
		if fetched.Valid && fetched.String != "" {
			t, _ := time.Parse(time.RFC3339Nano, fetched.String)
			e.FetchedAt = &t
		}
		if effective.Valid && effective.String != "" {
			t, _ := time.Parse(time.RFC3339Nano, effective.String)
			e.EffectiveAt = &t
		}
		if metaJSON != "" && metaJSON != "{}" {
			var m map[string]string
			if err := json.Unmarshal([]byte(metaJSON), &m); err == nil && len(m) > 0 {
				e.EvidenceMeta = m
			}
		}
		e.EvidenceAt, _ = time.Parse(time.RFC3339Nano, evAt)
		e.UpdatedAt, _ = time.Parse(time.RFC3339Nano, upd)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ReserveQuota atomically reserves amount from poolID for actionID inside a SQLite transaction.
// Concurrent tasks sharing a pool cannot overspend its verified RemainingUnits.
func (l *Ledger) ReserveQuota(ctx context.Context, poolID, actionID string, amount int64) error {
	if amount <= 0 {
		return nil
	}
	tx, err := l.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Idempotent check for the exact same actionID.
	var existingState string
	err = tx.QueryRowContext(ctx, `SELECT state FROM entitlement_reservations WHERE action_id = ?`, actionID).Scan(&existingState)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}

	var rem sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT remaining_units FROM entitlements WHERE quota_pool_id = ? LIMIT 1`, poolID).Scan(&rem)
	if err != nil {
		return err
	}
	if !rem.Valid {
		return ErrQuotaUnknown
	}

	var reserved int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(amount), 0) FROM entitlement_reservations
		WHERE pool_id = ? AND state = 'reserved'`, poolID).Scan(&reserved); err != nil {
		return err
	}
	if rem.Int64-reserved < amount {
		return fmt.Errorf("%w: remaining=%d reserved=%d need=%d", ErrInsufficientQuota, rem.Int64, reserved, amount)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO entitlement_reservations(action_id, pool_id, amount, state, created_at, updated_at)
		VALUES (?, ?, ?, 'reserved', ?, ?)`, actionID, poolID, amount, now, now); err != nil {
		return err
	}
	return tx.Commit()
}

// CommitReservation permanently deducts a reserved amount once the action succeeds.
func (l *Ledger) CommitReservation(ctx context.Context, actionID string) error {
	tx, err := l.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var poolID, state string
	var amount int64
	if err := tx.QueryRowContext(ctx, `SELECT pool_id, amount, state FROM entitlement_reservations WHERE action_id = ?`, actionID).
		Scan(&poolID, &amount, &state); err != nil {
		return err
	}
	if state == "committed" {
		return nil
	}
	if state != "reserved" {
		return fmt.Errorf("sect: cannot commit reservation in state %s", state)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `
		UPDATE entitlements SET remaining_units = remaining_units - ?, updated_at = ?
		WHERE quota_pool_id = ? AND remaining_units IS NOT NULL`, amount, now, poolID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE entitlement_reservations SET state = 'committed', updated_at = ? WHERE action_id = ?`, now, actionID); err != nil {
		return err
	}
	return tx.Commit()
}

// ReleaseReservation frees a pending reservation when an action is cancelled or fails before commit.
func (l *Ledger) ReleaseReservation(ctx context.Context, actionID string) error {
	_, err := l.store.DB().ExecContext(ctx, `
		UPDATE entitlement_reservations SET state = 'released', updated_at = ?
		WHERE action_id = ? AND state = 'reserved'`,
		time.Now().UTC().Format(time.RFC3339Nano), actionID)
	return err
}

// EvaluateRoute selects the safest zero-surprise route and clearly explains
// "为什么选择 / 可能扣哪里 / 还缺什么".
func (l *Ledger) EvaluateRoute(ctx context.Context, req RouteRequest, now time.Time) (core.RouteDecision, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ents, err := l.ListEntitlements(ctx)
	if err != nil {
		return core.RouteDecision{}, err
	}

	dec := core.RouteDecision{
		Selected:              "local_prep",
		Mode:                  "local_completed",
		PotentialChargeSource: "无（仅本机准备）",
		EvidenceAt:            now,
	}

	var apiWinner *Entitlement
	var webFallback *Entitlement

	for i := range ents {
		e := &ents[i]
		name := fmt.Sprintf("%s / %s", e.Provider, e.Product)

		if e.ExpiresAt != nil && now.After(*e.ExpiresAt) || e.VerificationState == VerifyExpired {
			dec.ExcludedCandidates = append(dec.ExcludedCandidates, core.CandidateExclusion{Candidate: name, Reason: "权益已过期"})
			continue
		}
		if req.BillingEntity != "" && e.BillingEntity != "" && e.BillingEntity != req.BillingEntity {
			dec.ExcludedCandidates = append(dec.ExcludedCandidates, core.CandidateExclusion{
				Candidate: name,
				Reason:    fmt.Sprintf("结算主体不匹配（权益=%s，任务=%s）", e.BillingEntity, req.BillingEntity),
			})
			continue
		}
		if e.VerificationState == VerifyPlanInferred || e.VerificationState == VerifyUnknown {
			dec.ExcludedCandidates = append(dec.ExcludedCandidates, core.CandidateExclusion{
				Candidate: name,
				Reason:    "仅套餐推测或状态未知，未获实测核验",
			})
			dec.MissingItems = append(dec.MissingItems, fmt.Sprintf("核实 %s 的实际资格与余额", name))
			continue
		}

		if e.EntryType == EntryWebOnly {
			if webFallback == nil {
				webFallback = e
			}
			continue
		}

		if e.EntryType == EntryAPI {
			if !req.AllowUpload {
				dec.ExcludedCandidates = append(dec.ExcludedCandidates, core.CandidateExclusion{Candidate: name, Reason: "未授权上传素材"})
				dec.MissingItems = append(dec.MissingItems, "授权仅上传本次所需的公开素材")
				continue
			}
			if e.PaymentModel == "prepaid" && !e.PrepaidActive {
				dec.ExcludedCandidates = append(dec.ExcludedCandidates, core.CandidateExclusion{Candidate: name, Reason: "预付账户未激活有效余额，无法消耗抵扣"})
				dec.MissingItems = append(dec.MissingItems, fmt.Sprintf("确认 %s 预付余额状态", name))
				continue
			}
			if e.RemainingUnits == nil {
				dec.ExcludedCandidates = append(dec.ExcludedCandidates, core.CandidateExclusion{Candidate: name, Reason: "实时余额未知，不能承诺零追加支出"})
				dec.MissingItems = append(dec.MissingItems, fmt.Sprintf("核实 %s 实时剩余额度", name))
				continue
			}
			if req.EstimatedUnits > 0 && *e.RemainingUnits < req.EstimatedUnits {
				dec.ExcludedCandidates = append(dec.ExcludedCandidates, core.CandidateExclusion{
					Candidate: name,
					Reason:    fmt.Sprintf("剩余额度不足（剩 %d %s，需 %d）", *e.RemainingUnits, e.UnitName, req.EstimatedUnits),
				})
				continue
			}
			if req.RequireZeroSpend && req.BudgetCapCents == 0 && e.VerificationState != VerifyVerifiedLive {
				dec.ExcludedCandidates = append(dec.ExcludedCandidates, core.CandidateExclusion{
					Candidate: name,
					Reason:    "严格零追加支出要求实时核验通过（verified_live）",
				})
				dec.MissingItems = append(dec.MissingItems, fmt.Sprintf("实测核验 %s 可用额度与抵扣规则", name))
				continue
			}
			if apiWinner == nil {
				apiWinner = e
			}
		}
	}

	if apiWinner != nil {
		dec.Selected = fmt.Sprintf("api:%s", apiWinner.ID)
		dec.Mode = "authorized_cloud"
		dec.WhyChosen = fmt.Sprintf("已核实 %s（%s）余额充足且授权齐备，可按操作编号预留后执行一次。", apiWinner.Product, apiWinner.PlanName)
		dec.PotentialChargeSource = fmt.Sprintf("%s（结算主体：%s，抵扣池：%s）", apiWinner.Provider, apiWinner.BillingEntity, apiWinner.QuotaPoolID)
		return dec, nil
	}

	if webFallback != nil {
		dec.Selected = fmt.Sprintf("manual:%s", webFallback.ID)
		dec.Mode = "manual_handoff"
		dec.WhyChosen = fmt.Sprintf("仅确认 %s 网页入口可用（不自动推断 API 用量）。已在本机生成分镜与手动包，由你核对点数后决定是否生成。", webFallback.Product)
		dec.PotentialChargeSource = fmt.Sprintf("%s 网页额度（待用户在页面核对实际点数）", webFallback.Product)
		return dec, nil
	}

	dec.Selected = "local_prep"
	dec.Mode = "waiting_confirmation"
	dec.WhyChosen = "当前没有能证明满足权限、主体与费用上限的自动生成路径，已保留本地分镜与素材清单，不外传、不扣费。"
	dec.PotentialChargeSource = "无（未向外部服务发起调用）"
	if len(dec.MissingItems) == 0 {
		dec.MissingItems = append(dec.MissingItems, "已确认可用且符合预算上限的生成入口")
	}
	return dec, nil
}
