package skills

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/store"
)

// Skill holds metadata and progressive-load body compatible with SKILL.md.
type Skill struct {
	ID                   string    `json:"id"`
	Name                 string    `json:"name"`
	Version              string    `json:"version"`
	Scope                string    `json:"scope"`
	Description          string    `json:"description"`
	Triggers             []string  `json:"triggers,omitempty"`
	AntiTriggers         []string  `json:"anti_triggers,omitempty"`
	RequiredCapabilities []string  `json:"required_capabilities,omitempty"`
	RequiredGrants       []string  `json:"required_grants,omitempty"`
	OfflineCapable       bool      `json:"offline_capable"`
	Enabled              bool      `json:"enabled"`
	ScriptsDisabled      bool      `json:"scripts_disabled"`
	Body                 string    `json:"body,omitempty"`
	SourcePath           string    `json:"source_path,omitempty"`
	PreviousVersion      string    `json:"previous_version,omitempty"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// Summary exposes only compact metadata prior to skill selection.
type Summary struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Version        string `json:"version"`
	Scope          string `json:"scope"`
	Description    string `json:"description"`
	OfflineCapable bool   `json:"offline_capable"`
	Enabled        bool   `json:"enabled"`
}

// SelectRequest configures progressive skill selection for a single step.
type SelectRequest struct {
	Scope             string
	TaskKind          string
	Query             string
	MentionedSkill    string
	AvailableGrants   []string
	UseAdaptiveRanker bool
	AllowNoSkill      bool
}

// SelectCandidate records a candidate score or hard-filter exclusion.
type SelectCandidate struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Score    float64 `json:"score"`
	Selected bool    `json:"selected"`
	Excluded string  `json:"excluded,omitempty"`
}

// SelectionResult reports the chosen skill (or "none") and byte overhead comparison.
type SelectionResult struct {
	SelectedID          string            `json:"selected_id"` // "none" when no skill is needed
	SelectedName        string            `json:"selected_name,omitempty"`
	SelectedVersion     string            `json:"selected_version,omitempty"`
	SelectedDigest      string            `json:"selected_digest,omitempty"`
	Body                string            `json:"body,omitempty"`
	Candidates          []SelectCandidate `json:"candidates"`
	FullInjectionBytes  int               `json:"full_injection_bytes"`
	MetaBytes           int               `json:"meta_bytes"`
	BodyBytes           int               `json:"body_bytes"`
	SavedBytes          int               `json:"saved_bytes"`
	AdaptiveBoostSource string            `json:"adaptive_boost_source,omitempty"`
}

// Registry manages SKILL.md metadata indexing, progressive loading, and safe toggles.
type Registry struct {
	store  *store.Store
	ranker *learning.Ranker
}

func NewRegistry(st *store.Store, ranker *learning.Ranker) *Registry {
	return &Registry{store: st, ranker: ranker}
}

// SeedBuiltins registers Linyan's bundled offline SKILL.md skills idempotently.
func (r *Registry) SeedBuiltins(ctx context.Context) error {
	for _, raw := range builtinSkillMarkdowns {
		sk, err := ParseSkillMD(raw.id, raw.scope, raw.content, "builtin:"+raw.id)
		if err != nil {
			return err
		}
		existing, err := r.Get(ctx, sk.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			// Upgrade the prior bundled weekly body while preserving local edits and toggles.
			if sk.ID == "weekly-report" && existing.SourcePath == sk.SourcePath && existing.Version == "1.0.0" {
				digest := fmt.Sprintf("%x", sha256.Sum256([]byte(existing.Description+"\n"+existing.Body)))
				if digest == "1e74833bcb54c7718bd13b422611951096c9675d15a62bb851c3712bf99e3f0c" {
					existing.Version, existing.Body, existing.UpdatedAt = sk.Version, sk.Body, time.Now().UTC()
					if err := r.Upsert(ctx, *existing); err != nil {
						return err
					}
				}
			}
			// Upgrade only the two unmodified bundled short-video texts.
			if sk.ID == "short-video-plan" && existing.SourcePath == sk.SourcePath && existing.Version == "1.0.0" {
				digest := fmt.Sprintf("%x", sha256.Sum256([]byte(existing.Description+"\n"+existing.Body)))
				switch digest {
				case "bfc057865e9568061c81c52e2fa1de2cfac72d6ae5afba5aaacec2678a15e518",
					"a01b54bf96236e787e886cd45233e6aab855c2631406769bf96cfc3c6ee63a10":
					existing.Version, existing.Description, existing.Body = sk.Version, sk.Description, sk.Body
					if strings.Join(existing.Triggers, ",") == "短片,视频,分镜,15秒,产品演示,video,flow,storyboard" {
						existing.Triggers = sk.Triggers
					}
					existing.RequiredCapabilities = slices.DeleteFunc(existing.RequiredCapabilities, func(cap string) bool {
						return cap == "sect_entitlement_check"
					})
					existing.UpdatedAt = time.Now().UTC()
					if err := r.Upsert(ctx, *existing); err != nil {
						return err
					}
				}
			}
			continue
		}
		if err := r.Upsert(ctx, sk); err != nil {
			return err
		}
	}
	return nil
}

// LoadFromDir indexes SKILL.md files from a trusted local directory.
// Scripts remain strictly disabled until explicitly reviewed by the user.
func (r *Registry) LoadFromDir(ctx context.Context, dir string) (int, error) {
	if dir == "" {
		return 0, nil
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return 0, nil
	}
	count := 0
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.EqualFold(d.Name(), "SKILL.md") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		id := filepath.Base(filepath.Dir(path))
		if id == "." || id == "" {
			id = "local-skill"
		}
		sk, err := ParseSkillMD(id, string(core.ScopePersonal), string(data), path)
		if err != nil {
			return nil
		}
		sk.ScriptsDisabled = true
		if err := r.Upsert(ctx, sk); err != nil {
			return err
		}
		count++
		return nil
	})
	return count, err
}

// ParseSkillMD parses YAML-style frontmatter + Markdown body compatible with Agent Skills.
func ParseSkillMD(defaultID, scope, raw, sourcePath string) (Skill, error) {
	sk := Skill{
		ID:              defaultID,
		Name:            defaultID,
		Version:         "1.0.0",
		Scope:           scope,
		OfflineCapable:  true,
		Enabled:         true,
		ScriptsDisabled: true,
		SourcePath:      sourcePath,
		UpdatedAt:       time.Now().UTC(),
	}

	text := strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.HasPrefix(text, "---\n") {
		rest := text[4:]
		if idx := strings.Index(rest, "\n---\n"); idx >= 0 {
			fm := rest[:idx]
			sk.Body = strings.TrimSpace(rest[idx+5:])
			for _, line := range strings.Split(fm, "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				k = strings.TrimSpace(k)
				v = strings.Trim(strings.TrimSpace(v), `"'`)
				switch k {
				case "name":
					if v != "" {
						sk.Name = v
						if sk.ID == "" {
							sk.ID = v
						}
					}
				case "version":
					if v != "" {
						sk.Version = v
					}
				case "description":
					sk.Description = v
				case "scope":
					if v != "" {
						sk.Scope = v
					}
				case "triggers":
					sk.Triggers = splitCSV(v)
				case "anti_triggers":
					sk.AntiTriggers = splitCSV(v)
				case "required_capabilities":
					sk.RequiredCapabilities = splitCSV(v)
				case "required_grants":
					sk.RequiredGrants = splitCSV(v)
				case "offline_capable":
					sk.OfflineCapable = !strings.EqualFold(v, "false")
				}
			}
			return sk, nil
		}
	}
	sk.Body = strings.TrimSpace(text)
	return sk, nil
}

func splitCSV(v string) []string {
	v = strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(v), "]"), "[")
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.Trim(strings.TrimSpace(p), `"'`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (r *Registry) Upsert(ctx context.Context, sk Skill) error {
	if sk.UpdatedAt.IsZero() {
		sk.UpdatedAt = time.Now().UTC()
	}
	if sk.Scope == "" {
		sk.Scope = string(core.ScopePersonal)
	}
	if sk.Version == "" {
		sk.Version = "1.0.0"
	}
	return r.store.AssetTransaction(ctx, func(tx *store.Store) error {
		reg := NewRegistry(tx, r.ranker)
		previous, err := reg.Get(ctx, sk.ID)
		if err != nil {
			return err
		}
		next := NewRevision(sk, "")
		if previous != nil {
			parent := NewRevision(*previous, "")
			if _, err := reg.saveRevision(ctx, parent); err != nil {
				return err
			}
			if parent.Digest != next.Digest {
				next.ParentDigest = parent.Digest
			}
		}
		if _, err := reg.saveRevision(ctx, next); err != nil {
			return err
		}
		return reg.writeSkill(ctx, sk)
	})
}

func (r *Registry) writeSkill(ctx context.Context, sk Skill) error {
	trig, _ := json.Marshal(sk.Triggers)
	anti, _ := json.Marshal(sk.AntiTriggers)
	caps, _ := json.Marshal(sk.RequiredCapabilities)
	grts, _ := json.Marshal(sk.RequiredGrants)
	_, err := r.store.Queries().ExecContext(ctx, `
		INSERT INTO skill_versions(id, name, version, scope, description, triggers_json, anti_triggers_json,
			required_capabilities_json, required_grants_json, offline_capable, enabled, scripts_disabled,
			body, source_path, previous_version, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, version=excluded.version, scope=excluded.scope, description=excluded.description,
			triggers_json=excluded.triggers_json, anti_triggers_json=excluded.anti_triggers_json,
			required_capabilities_json=excluded.required_capabilities_json, required_grants_json=excluded.required_grants_json,
			offline_capable=excluded.offline_capable, enabled=excluded.enabled, scripts_disabled=excluded.scripts_disabled,
			body=excluded.body, source_path=excluded.source_path, previous_version=excluded.previous_version,
			updated_at=excluded.updated_at`,
		sk.ID, sk.Name, sk.Version, sk.Scope, sk.Description, string(trig), string(anti),
		string(caps), string(grts), bInt(sk.OfflineCapable), bInt(sk.Enabled), bInt(sk.ScriptsDisabled),
		sk.Body, sk.SourcePath, sk.PreviousVersion, sk.UpdatedAt.Format(time.RFC3339Nano),
	)
	return err
}

func (r *Registry) Get(ctx context.Context, id string) (*Skill, error) {
	var sk Skill
	var trig, anti, caps, grts, upd string
	var off, en, sd int
	err := r.store.Queries().QueryRowContext(ctx, `
		SELECT id, name, version, scope, description, triggers_json, anti_triggers_json,
			required_capabilities_json, required_grants_json, offline_capable, enabled, scripts_disabled,
			body, source_path, previous_version, updated_at
		FROM skill_versions WHERE id = ?`, id).
		Scan(&sk.ID, &sk.Name, &sk.Version, &sk.Scope, &sk.Description, &trig, &anti,
			&caps, &grts, &off, &en, &sd, &sk.Body, &sk.SourcePath, &sk.PreviousVersion, &upd)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(trig), &sk.Triggers)
	_ = json.Unmarshal([]byte(anti), &sk.AntiTriggers)
	_ = json.Unmarshal([]byte(caps), &sk.RequiredCapabilities)
	_ = json.Unmarshal([]byte(grts), &sk.RequiredGrants)
	sk.OfflineCapable = off != 0
	sk.Enabled = en != 0
	sk.ScriptsDisabled = sd != 0
	sk.UpdatedAt, _ = time.Parse(time.RFC3339Nano, upd)
	return &sk, nil
}

func (r *Registry) ListAll(ctx context.Context) ([]Skill, error) {
	rows, err := r.store.Queries().QueryContext(ctx, `
		SELECT id, name, version, scope, description, triggers_json, anti_triggers_json,
			required_capabilities_json, required_grants_json, offline_capable, enabled, scripts_disabled,
			body, source_path, previous_version, updated_at
		FROM skill_versions ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Skill
	for rows.Next() {
		var sk Skill
		var trig, anti, caps, grts, upd string
		var off, en, sd int
		if err := rows.Scan(&sk.ID, &sk.Name, &sk.Version, &sk.Scope, &sk.Description, &trig, &anti,
			&caps, &grts, &off, &en, &sd, &sk.Body, &sk.SourcePath, &sk.PreviousVersion, &upd); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(trig), &sk.Triggers)
		_ = json.Unmarshal([]byte(anti), &sk.AntiTriggers)
		_ = json.Unmarshal([]byte(caps), &sk.RequiredCapabilities)
		_ = json.Unmarshal([]byte(grts), &sk.RequiredGrants)
		sk.OfflineCapable = off != 0
		sk.Enabled = en != 0
		sk.ScriptsDisabled = sd != 0
		sk.UpdatedAt, _ = time.Parse(time.RFC3339Nano, upd)
		out = append(out, sk)
	}
	return out, rows.Err()
}

// ListSummaries returns stage-1 metadata only (never loads full Markdown bodies).
func (r *Registry) ListSummaries(ctx context.Context, scope string) ([]Summary, error) {
	all, err := r.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(all))
	for _, sk := range all {
		if scope != "" && !core.MatchesScope(sk.Scope, scope) {
			continue
		}
		out = append(out, Summary{
			ID:             sk.ID,
			Name:           sk.Name,
			Version:        sk.Version,
			Scope:          sk.Scope,
			Description:    sk.Description,
			OfflineCapable: sk.OfflineCapable,
			Enabled:        sk.Enabled,
		})
	}
	return out, nil
}

// SetEnabled toggles a skill's enabled state. Disabled skills are never selected even when @mentioned.
func (r *Registry) SetEnabled(ctx context.Context, id string, enabled bool) error {
	return r.store.AssetTransaction(ctx, func(tx *store.Store) error {
		if enabled {
			reg := NewRegistry(tx, r.ranker)
			current, err := reg.Get(ctx, id)
			if err != nil {
				return err
			}
			if current != nil && !current.Enabled && current.SourcePath == "" && current.ScriptsDisabled {
				var imported bool
				err := tx.Queries().QueryRowContext(ctx, `SELECT v.imported AND NOT EXISTS (
					SELECT 1 FROM skill_activation_history h WHERE h.skill_id = v.skill_id AND h.current_digest = v.digest)
					FROM skill_revision_history v WHERE v.skill_id = ? AND v.digest = ?`, id, NewRevision(*current, "").Digest).Scan(&imported)
				if err != nil && err != sql.ErrNoRows {
					return err
				}
				if imported {
					return ErrReviewRequired
				}
			}
		}
		_, err := tx.Queries().ExecContext(ctx, `UPDATE skill_versions SET enabled = ?, updated_at = ? WHERE id = ?`,
			bInt(enabled), time.Now().UTC().Format(time.RFC3339Nano), id)
		return err
	})
}

// Select implements 3-stage progressive loading:
// 1. Hard-filter disabled/out-of-scope/missing-grant skills.
// 2. Score metadata summaries with keywords, anti-triggers, explicit @mention, and optional Go ranker.
// 3. Load full SKILL.md body ONLY for the single selected skill (or "none").
func (r *Registry) Select(ctx context.Context, req SelectRequest) (SelectionResult, error) {
	all, err := r.ListAll(ctx)
	if err != nil {
		return SelectionResult{}, err
	}
	grantSet := make(map[string]struct{}, len(req.AvailableGrants))
	for _, g := range req.AvailableGrants {
		grantSet[g] = struct{}{}
	}
	qLower := strings.ToLower(req.Query)

	res := SelectionResult{SelectedID: "none"}
	var activeW learning.Weights
	if req.UseAdaptiveRanker && r.ranker != nil {
		activeW, res.AdaptiveBoostSource, _ = r.ranker.ActiveWeights(ctx)
	}

	type scored struct {
		skill Skill
		score float64
	}
	var pool []scored

	for _, sk := range all {
		res.FullInjectionBytes += len(sk.Name) + len(sk.Description) + len(sk.Body)
		cand := SelectCandidate{ID: sk.ID, Name: sk.Name}

		if !sk.Enabled {
			cand.Excluded = "技能已禁用"
			res.Candidates = append(res.Candidates, cand)
			continue
		}
		if req.Scope != "" && !core.MatchesScope(sk.Scope, req.Scope) {
			cand.Excluded = "超出当前作用域"
			res.Candidates = append(res.Candidates, cand)
			continue
		}
		missingGrant := ""
		for _, g := range sk.RequiredGrants {
			if _, ok := grantSet[g]; !ok {
				missingGrant = g
				break
			}
		}
		if missingGrant != "" {
			cand.Excluded = fmt.Sprintf("缺少权限: %s", missingGrant)
			res.Candidates = append(res.Candidates, cand)
			continue
		}

		// Only metadata counts toward stage-2 selection context.
		res.MetaBytes += len(sk.Name) + len(sk.Description) + 16

		score := 0.0
		if req.MentionedSkill != "" && (strings.EqualFold(req.MentionedSkill, sk.ID) || strings.EqualFold(req.MentionedSkill, sk.Name)) {
			score += 100.0
		}
		kwHits := 0.0
		for _, tr := range sk.Triggers {
			if tr != "" && strings.Contains(qLower, strings.ToLower(tr)) {
				kwHits += 1.0
			}
		}
		if strings.Contains(qLower, strings.ToLower(sk.Name)) || strings.Contains(qLower, strings.ToLower(sk.ID)) {
			kwHits += 1.5
		}
		for _, anti := range sk.AntiTriggers {
			if anti != "" && strings.Contains(qLower, strings.ToLower(anti)) {
				kwHits -= 2.5
			}
		}
		score += kwHits * 2.0

		if req.UseAdaptiveRanker && r.ranker != nil {
			boost, _ := r.ranker.CandidateOverrideBoost(ctx, req.Scope, req.TaskKind, sk.ID)
			scopeMatch := 0.0
			if sk.Scope == req.Scope {
				scopeMatch = 1.0
			}
			score += r.ranker.Score(activeW, learning.Features{
				KeywordMatch:  kwHits,
				ScopeMatch:    scopeMatch,
				OverrideBoost: boost,
			})
		}

		cand.Score = score
		res.Candidates = append(res.Candidates, cand)
		pool = append(pool, scored{skill: sk, score: score})
	}

	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].score != pool[j].score {
			return pool[i].score > pool[j].score
		}
		return pool[i].skill.ID < pool[j].skill.ID
	})

	threshold := 0.5
	if len(pool) > 0 && (pool[0].score >= threshold || !req.AllowNoSkill) {
		winner := pool[0].skill
		res.SelectedID = winner.ID
		res.SelectedName = winner.Name
		res.SelectedVersion = winner.Version
		res.SelectedDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(winner.Body)))
		res.Body = winner.Body
		res.BodyBytes = len(winner.Body)
		for i := range res.Candidates {
			if res.Candidates[i].ID == winner.ID {
				res.Candidates[i].Selected = true
			}
		}
	}

	res.SavedBytes = res.FullInjectionBytes - (res.MetaBytes + res.BodyBytes)
	if res.SavedBytes < 0 {
		res.SavedBytes = 0
	}
	return res, nil
}

func bInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
