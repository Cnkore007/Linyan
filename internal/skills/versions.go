package skills

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/store"
)

var (
	ErrVersionConflict = errors.New("skill version changed")
	ErrVersionMissing  = errors.New("skill version not found")
	ErrReviewRequired  = errors.New("restored skill requires explicit version review")
)

// Revision holds an immutable portable skill and its parent content digest.
type Revision struct {
	Digest       string `json:"digest"`
	ParentDigest string `json:"parent_digest,omitempty"`
	Skill        Skill  `json:"skill"`
	Imported     bool   `json:"imported,omitempty"`
}

type VersionList struct {
	CurrentDigest  string     `json:"current_digest"`
	PreviousDigest string     `json:"previous_digest,omitempty"`
	Versions       []Revision `json:"versions"`
}

func NewRevision(sk Skill, parent string) Revision {
	sk.SourcePath = ""
	sk.ScriptsDisabled = true
	sk.Enabled = false
	content := sk
	content.PreviousVersion = ""
	content.UpdatedAt = time.Time{}
	for _, values := range []*[]string{&content.Triggers, &content.AntiTriggers, &content.RequiredCapabilities, &content.RequiredGrants} {
		*values = slices.Clone(*values)
		if len(*values) == 0 {
			*values = nil
		}
	}
	body, _ := json.Marshal(content)
	return Revision{Digest: fmt.Sprintf("%x", sha256.Sum256(body)), ParentDigest: parent, Skill: sk}
}

func (v Revision) Valid() bool {
	if v.Skill.ID == "" || v.Skill.Scope == "" || v.Skill.Version == "" || v.Digest != NewRevision(v.Skill, "").Digest || v.ParentDigest == v.Digest {
		return false
	}
	if v.ParentDigest == "" {
		return true
	}
	p, err := hex.DecodeString(v.ParentDigest)
	return err == nil && len(p) == sha256.Size
}

func (r *Registry) saveRevision(ctx context.Context, v Revision) (bool, error) {
	if !v.Valid() {
		return false, errors.New("invalid skill revision")
	}
	portable := NewRevision(v.Skill, v.ParentDigest)
	body, err := json.Marshal(portable.Skill)
	if err != nil {
		return false, err
	}
	result, err := r.store.Queries().ExecContext(ctx, `
		INSERT INTO skill_revision_history(skill_id, digest, parent_digest, payload_json, imported)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(skill_id, digest) DO NOTHING`,
		v.Skill.ID, v.Digest, v.ParentDigest, string(body), bInt(v.Imported))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n != 0, err
}

func (r *Registry) ListVersions(ctx context.Context, id string) (VersionList, error) {
	current, err := r.Get(ctx, id)
	if err != nil {
		return VersionList{}, err
	}
	var out VersionList
	out.Versions = []Revision{}
	rows, err := r.store.Queries().QueryContext(ctx, `SELECT digest, parent_digest, payload_json, imported
		FROM skill_revision_history WHERE skill_id = ? ORDER BY digest`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var version Revision
		var payload string
		if err := rows.Scan(&version.Digest, &version.ParentDigest, &payload, &version.Imported); err != nil {
			return out, err
		}
		if err := json.Unmarshal([]byte(payload), &version.Skill); err != nil {
			return out, err
		}
		out.Versions = append(out.Versions, version)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	if current != nil {
		v := NewRevision(*current, "")
		out.CurrentDigest = v.Digest
		err := r.store.Queries().QueryRowContext(ctx, `SELECT previous_digest FROM skill_activation_history
			WHERE skill_id = ? AND current_digest = ?`, id, v.Digest).Scan(&out.PreviousDigest)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		if !slices.ContainsFunc(out.Versions, func(row Revision) bool { return row.Digest == v.Digest }) {
			out.Versions = append(out.Versions, v)
		}
	}
	return out, nil
}

// ImportVersions preserves each incoming branch. A missing local head is installed paused.
func (r *Registry) ImportVersions(ctx context.Context, versions []Revision, heads []Skill) (int, int, error) {
	var inserted, restoredHeads int
	err := r.store.AssetTransaction(ctx, func(tx *store.Store) error {
		reg := NewRegistry(tx, r.ranker)
		for _, v := range versions {
			v.Imported = true
			added, err := reg.saveRevision(ctx, v)
			if err != nil {
				return err
			}
			if added {
				inserted++
			}
		}
		for _, head := range heads {
			existing, err := reg.Get(ctx, head.ID)
			if err != nil {
				return err
			}
			if existing != nil {
				continue
			}
			if err := reg.writeSkill(ctx, NewRevision(head, "").Skill); err != nil {
				return err
			}
			restoredHeads++
		}
		return nil
	})
	return inserted, restoredHeads, err
}

// ActivateVersion requires review of the selected digest against the current head.
// Imported versions keep scripts paused, and slot activation cannot change scope.
func (r *Registry) ActivateVersion(ctx context.Context, id, digest, expected string, confirmed bool) (VersionList, error) {
	if !confirmed {
		return VersionList{}, ErrReviewRequired
	}
	var result VersionList
	err := r.store.AssetTransaction(ctx, func(tx *store.Store) error {
		reg := NewRegistry(tx, r.ranker)
		current, err := reg.Get(ctx, id)
		if err != nil {
			return err
		}
		if current == nil {
			return ErrVersionMissing
		}
		versions, err := reg.ListVersions(ctx, id)
		if err != nil {
			return err
		}
		if versions.CurrentDigest != expected {
			return ErrVersionConflict
		}
		index := slices.IndexFunc(versions.Versions, func(v Revision) bool { return v.Digest == digest && v.Skill.Scope == current.Scope })
		if index < 0 {
			return ErrVersionMissing
		}
		if _, err := reg.saveRevision(ctx, NewRevision(*current, "")); err != nil {
			return err
		}
		v := versions.Versions[index].Skill
		v.Enabled = true
		v.UpdatedAt = time.Now().UTC()
		if err := reg.writeSkill(ctx, v); err != nil {
			return err
		}
		previous := versions.CurrentDigest
		if previous == digest {
			previous = versions.PreviousDigest
		}
		if _, err := tx.Queries().ExecContext(ctx, `INSERT INTO skill_activation_history(skill_id, current_digest, previous_digest)
			VALUES (?, ?, ?) ON CONFLICT(skill_id) DO UPDATE SET current_digest = excluded.current_digest, previous_digest = excluded.previous_digest`, id, digest, previous); err != nil {
			return err
		}
		result, err = reg.ListVersions(ctx, id)
		return err
	})
	return result, err
}
