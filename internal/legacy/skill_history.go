package legacy

import (
	"context"
	"fmt"
	"slices"

	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

// SkillConflict shows the local and incoming heads without changing the catalog.
type SkillConflict struct {
	SkillID  string          `json:"skill_id"`
	Current  skills.Revision `json:"current"`
	Incoming skills.Revision `json:"incoming"`
}

func validateSkillHistory(heads []skills.Skill, versions []skills.Revision, hasHistory bool) ([]skills.Revision, error) {
	entries := make(map[string]skills.Revision)
	for _, v := range versions {
		if !v.Valid() || entries[v.Digest].Digest != "" {
			return nil, fmt.Errorf("%w: invalid or duplicate skill revision", ErrIntegrityMismatch)
		}
		entries[v.Digest] = v
	}
	for _, head := range heads {
		revision := skills.NewRevision(head, "")
		if hasHistory && entries[revision.Digest].Digest == "" {
			return nil, fmt.Errorf("%w: missing revision for skill %s", ErrIntegrityMismatch, head.ID)
		}
		if !hasHistory {
			if !revision.Valid() {
				return nil, fmt.Errorf("%w: invalid skill %s", ErrIntegrityMismatch, head.ID)
			}
			versions = append(versions, revision)
		}
	}
	for _, v := range versions {
		seen := map[string]bool{v.Digest: true}
		for parent := v.ParentDigest; parent != ""; parent = entries[parent].ParentDigest {
			p, present := entries[parent]
			if !present || p.Skill.ID != v.Skill.ID || p.Skill.Scope != v.Skill.Scope || seen[parent] {
				return nil, fmt.Errorf("%w: invalid parent for skill %s", ErrIntegrityMismatch, v.Skill.ID)
			}
			seen[parent] = true
		}
	}
	return versions, nil
}

func listSkillConflicts(ctx context.Context, target *store.Store, data snapshotContentsData) ([]SkillConflict, error) {
	registry := skills.NewRegistry(target, nil)
	var conflicts []SkillConflict
	for _, head := range data.skills {
		current, err := registry.Get(ctx, head.ID)
		if err != nil {
			return nil, err
		}
		if current == nil {
			continue
		}
		versions, err := registry.ListVersions(ctx, head.ID)
		if err != nil {
			return nil, err
		}
		index := slices.IndexFunc(versions.Versions, func(v skills.Revision) bool { return v.Digest == versions.CurrentDigest })
		if index < 0 {
			return nil, fmt.Errorf("skill %s has no current revision", head.ID)
		}
		local := versions.Versions[index]
		local.Skill.Enabled = current.Enabled
		incoming := skills.NewRevision(head, "")
		if local.Digest == incoming.Digest {
			continue
		}
		for _, revision := range data.skillHistory {
			if revision.Digest == incoming.Digest {
				incoming = revision
				break
			}
		}
		incoming.Imported = true
		incoming.Skill = skills.NewRevision(incoming.Skill, "").Skill
		conflicts = append(conflicts, SkillConflict{SkillID: head.ID, Current: local, Incoming: incoming})
	}
	return conflicts, nil
}
