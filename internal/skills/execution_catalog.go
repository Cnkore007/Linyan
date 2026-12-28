package skills

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

// ExecutionCandidate is the body-free directory entry considered by the scheduler.
type ExecutionCandidate struct {
	ID          string  `json:"id"`
	Version     string  `json:"version"`
	Description string  `json:"description"`
	Score       float64 `json:"score"`
	updatedAt   string
}

type ExecutionCatalogRequest struct {
	Scope        string
	TaskKind     string
	CustomerID   string
	Query        string
	Capabilities []string
	Grants       []string
	RequireLocal bool
}

// ExecutionCatalog applies scheduler capability limits before ranking. It uses
// the query handle supplied by the caller, including during claim transactions.
func ExecutionCatalog(ctx context.Context, st *store.Store, req ExecutionCatalogRequest) ([]ExecutionCandidate, error) {
	rows, err := st.Queries().QueryContext(ctx, `SELECT id, version, description, name, scope,
triggers_json, anti_triggers_json, required_capabilities_json, required_grants_json, updated_at
FROM skill_versions WHERE enabled=1 AND scripts_disabled=1 AND (?=0 OR offline_capable=1)
AND (scope=? OR scope=?) ORDER BY id`, bInt(req.RequireLocal), req.Scope, string(core.ScopePersonal))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var catalog []ExecutionCandidate
	query := strings.ToLower(req.Query)
	for rows.Next() {
		var candidate ExecutionCandidate
		var name, scope string
		var triggers, antiTriggers, capabilities, grants []byte
		if err := rows.Scan(&candidate.ID, &candidate.Version, &candidate.Description, &name, &scope,
			&triggers, &antiTriggers, &capabilities, &grants, &candidate.updatedAt); err != nil {
			return nil, err
		}
		if !supportsAll(capabilities, req.Capabilities) || !supportsAll(grants, req.Grants) {
			continue
		}
		positive := matchingKeywords(query, triggers)
		negative := matchingKeywords(query, antiTriggers)
		nameMatch := strings.Contains(query, strings.ToLower(candidate.ID)) || name != "" && strings.Contains(query, strings.ToLower(name))
		if positive == 0 && !nameMatch && candidate.ID != strings.ReplaceAll(req.TaskKind, "_", "-") || negative > 0 {
			continue
		}
		candidate.Score = float64(positive * 2)
		if nameMatch || candidate.ID == strings.ReplaceAll(req.TaskKind, "_", "-") {
			candidate.Score += 3
		}
		if scope == req.Scope && scope != string(core.ScopePersonal) {
			candidate.Score++
		}
		catalog = append(catalog, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// Quality evidence must be from the same task kind and exact scope. This
	// stable bounded boost uses the user's verified adoptions and overrides.
	for i := range catalog {
		quality, err := verifiedRoutingQuality(ctx, st, req, catalog[i])
		if err != nil {
			return nil, err
		}
		catalog[i].Score += max(-2, min(2, quality))
	}
	slices.SortStableFunc(catalog, func(a, b ExecutionCandidate) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		default:
			return strings.Compare(a.ID, b.ID)
		}
	})
	return catalog, nil
}

func verifiedRoutingQuality(ctx context.Context, st *store.Store, req ExecutionCatalogRequest, candidate ExecutionCandidate) (float64, error) {
	var score float64
	err := st.Queries().QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE
WHEN kind='adopted' THEN 1.0 WHEN kind='revoked' THEN -1.0 ELSE 0 END), 0) FROM (
    SELECT DISTINCT history.task_id, json_extract(history.event_json, '$.kind') AS kind
    FROM execution_history history JOIN tasks ON tasks.id=history.task_id
    WHERE tasks.scope=? AND tasks.kind=? AND COALESCE(json_extract(tasks.metadata_json, '$.customer_id'), '')=?
      AND json_extract(history.event_json, '$.revision_id')=tasks.revision
      AND json_extract(history.event_json, '$.run_id')=tasks.active_run_id
      AND json_extract(history.event_json, '$.skill_id')=?
      AND json_extract(history.event_json, '$.skill_version')=?
      AND json_extract(history.event_json, '$.kind') IN ('adopted','revoked')
)`, req.Scope, req.TaskKind, req.CustomerID, candidate.ID, candidate.Version).Scan(&score)
	return score, err
}

func supportsAll(requirements []byte, grants []string) bool {
	var parsed []string
	if json.Unmarshal(requirements, &parsed) != nil {
		return false
	}
	for _, requirement := range parsed {
		if !slices.Contains(grants, requirement) {
			return false
		}
	}
	return true
}

func matchingKeywords(query string, raw []byte) int {
	var keywords []string
	if json.Unmarshal(raw, &keywords) != nil {
		return 0
	}
	n := 0
	for _, keyword := range keywords {
		if keyword != "" && strings.Contains(query, strings.ToLower(keyword)) {
			n++
		}
	}
	return n
}

// LoadExecutionBody retrieves one exact version after metadata-based selection.
func LoadExecutionBody(ctx context.Context, st *store.Store, candidate ExecutionCandidate) (string, error) {
	var body string
	err := st.Queries().QueryRowContext(ctx, `SELECT body FROM skill_versions
WHERE id=? AND version=? AND updated_at=? AND enabled=1 AND scripts_disabled=1`,
		candidate.ID, candidate.Version, candidate.updatedAt).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("技能已变更，请重新选择")
	}
	return body, err
}
