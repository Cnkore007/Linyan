package legacy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

type snapshotContentsData struct {
	persona       core.Persona
	projects      []core.Project
	policies      []core.Policy
	policyHistory []policy.PolicyHistoryEntry
	nodes         []core.MemoryNode
	edges         []core.MemoryEdge
	tombs         []core.MemoryTombstone
	tasks         []core.Task
	actions       []core.Action
	artifacts     []core.Artifact
	history       []artifactHistoryEntry
	skills        []skills.Skill
	evals         []store.EvalCaseRecord
}

// Decode every recognized entry before preview or merge. Previously, invalid
// JSON could be silently skipped while the snapshot was recorded as imported.
func decodeSnapshot(files map[string][]byte) (snapshotContentsData, error) {
	var data snapshotContentsData
	for _, entry := range []struct {
		path string
		into any
	}{
		{"profile/persona.json", &data.persona},
		{"workspace/projects.json", &data.projects},
		{"preferences/policies.json", &data.policies},
		{"preferences/policy_history.json", &data.policyHistory},
		{"memory/nodes.json", &data.nodes},
		{"memory/edges.json", &data.edges},
		{"memory/tombstones.json", &data.tombs},
		{"workflows/queue.json", &data.tasks},
		{"workflows/receipts.json", &data.actions},
		{"artifacts/index.json", &data.artifacts},
		{"artifacts/history.json", &data.history},
		{"skills/index.json", &data.skills},
		{"evaluation/cases.json", &data.evals},
	} {
		if body, ok := files[entry.path]; ok {
			if err := json.Unmarshal(body, entry.into); err != nil {
				return snapshotContentsData{}, fmt.Errorf("%w: invalid data in %s: %v", ErrIntegrityMismatch, entry.path, err)
			}
		}
	}
	seen := make(map[protectedRow]bool)
	for _, record := range data.recordIDs() {
		if record.id == "" || seen[record] {
			return snapshotContentsData{}, fmt.Errorf("%w: missing or duplicate %s identifier", ErrIntegrityMismatch, record.table)
		}
		seen[record] = true
	}
	if err := validateArtifactHistory(data.artifacts, data.history); err != nil {
		return snapshotContentsData{}, err
	}
	return data, nil
}

// Inspect verifies a .linyan archive offline without mutating the target.
func Inspect(ctx context.Context, archivePath, passphrase string, target *store.Store) (InspectReport, error) {
	m, files, err := readAndVerifyArchive(ctx, archivePath, passphrase, nil)
	if err != nil {
		return InspectReport{}, err
	}
	data, err := decodeSnapshot(files)
	if err != nil {
		return InspectReport{}, err
	}
	rep := InspectReport{
		Format: m.Format, FormatVersion: m.FormatVersion, SnapshotID: m.SnapshotID,
		CreatedAt: m.CreatedAt, SourcePlatform: m.SourcePlatform, Encrypted: m.Encrypted,
		NodeCount: len(data.nodes), EdgeCount: len(data.edges), TombstoneCount: len(data.tombs),
		SkillCount: len(data.skills), TaskCount: len(data.tasks), ReceiptCount: len(data.actions),
		AttachmentCount: len(m.Attachments), ArtifactCount: len(data.artifacts), EvalCaseCount: len(data.evals),
		ArtifactVersionCount: len(data.history), PolicyHistoryCount: len(data.policyHistory),
		ReauthItems: []string{"请重新确认外部服务授权、设备能力和本机来源", "请复核恢复的脚本与插件", "请复核恢复后暂停的任务与计划"},
	}
	for _, entry := range m.Files {
		rep.PayloadBytes += entry.Bytes
	}
	for _, attachment := range m.Attachments {
		rep.AttachmentBytes += attachment.Bytes
	}
	for _, n := range data.nodes {
		rep.Warnings = append(rep.Warnings, scanSensitive("memory:"+n.ID, n.Text)...)
	}
	for _, a := range data.artifacts {
		rep.Warnings = append(rep.Warnings, scanSensitive("artifact:"+a.ID, a.Content)...)
	}
	if target == nil {
		return rep, nil
	}
	rep.AlreadyImported, err = target.HasLegacySnapshot(ctx, m.SnapshotID)
	if err != nil {
		return InspectReport{}, err
	}
	if rep.AlreadyImported {
		return rep, nil
	}
	for _, n := range data.nodes {
		existing, err := target.GetMemoryNode(ctx, n.ID)
		if err != nil {
			return InspectReport{}, err
		}
		if existing != nil && (existing.Text != n.Text || existing.Scope != n.Scope) {
			rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("记忆冲突：%s", n.ID))
		}
	}
	for _, tomb := range data.tombs {
		existing, err := target.GetMemoryNode(ctx, tomb.NodeID)
		if err != nil {
			return InspectReport{}, err
		}
		if existing != nil && existing.Scope == tomb.Scope {
			rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("删除记录将移除本机记忆：%s", tomb.NodeID))
		}
	}
	for _, record := range data.protectedRows() {
		exists, err := record.exists(ctx, target)
		if err != nil {
			return InspectReport{}, err
		}
		if exists {
			rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("本机已有记录，保留本机版本：%s (%s)", record.id, record.table))
		}
	}
	projects, err := target.ListProjects(ctx)
	if err != nil {
		return InspectReport{}, err
	}
	projectByScope := make(map[string]string, len(projects))
	for _, project := range projects {
		projectByScope[project.Scope] = project.ID
	}
	for _, project := range data.projects {
		if id := projectByScope[project.Scope]; id != "" && id != project.ID {
			rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("项目范围已存在，使用本机项目：%s", project.Scope))
		}
	}
	for _, incoming := range m.Attachments {
		current, err := target.GetLegacyAttachment(ctx, incoming.ID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return InspectReport{}, err
		}
		if current.Bytes != incoming.Bytes || current.SHA256 != incoming.SHA256 || current.Name != incoming.Name {
			rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("附件冲突，合并将停止：%s", incoming.ID))
		}
	}
	return rep, nil
}

// Restore validates the complete archive before opening the merge transaction.
func Restore(ctx context.Context, target *store.Store, archivePath string, opts RestoreOptions) (RestoreResult, error) {
	file, info, err := openRegularFile(archivePath)
	if err != nil {
		return RestoreResult{}, err
	}
	defer file.Close()
	m, files, err := verifyArchiveFile(ctx, file, info.Size(), opts.Passphrase, nil)
	if err != nil {
		return RestoreResult{}, err
	}
	data, err := decodeSnapshot(files)
	if err != nil {
		return RestoreResult{}, err
	}
	var result RestoreResult
	err = target.Transaction(ctx, func(tx *store.Store) error {
		var err error
		result, err = restoreSnapshot(ctx, tx, file, info.Size(), m, data, opts)
		return err
	})
	if err != nil {
		return RestoreResult{}, err
	}
	return result, nil
}

// protectedRow names a fixed schema identity used by both preview and merge.
// The table is supplied by code, while archive values are bound parameters.
type protectedRow struct {
	table string
	id    string
}

func (r protectedRow) exists(ctx context.Context, target *store.Store) (bool, error) {
	var exists bool
	err := target.Queries().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+r.table+" WHERE id = ?)", r.id).Scan(&exists)
	return exists, err
}

func (data snapshotContentsData) protectedRows() []protectedRow {
	var rows []protectedRow
	if data.persona.ID != "" {
		rows = append(rows, protectedRow{"personas", data.persona.ID})
	}
	for _, p := range data.projects {
		rows = append(rows, protectedRow{"projects", p.ID})
	}
	for _, p := range data.policies {
		rows = append(rows, protectedRow{"policies", p.ID})
	}
	for _, t := range data.tasks {
		rows = append(rows, protectedRow{"tasks", t.ID})
	}
	for _, a := range data.actions {
		rows = append(rows, protectedRow{"actions", a.ID})
	}
	for _, a := range data.artifacts {
		rows = append(rows, protectedRow{"artifacts", a.ID})
	}
	for _, sk := range data.skills {
		rows = append(rows, protectedRow{"skill_versions", sk.ID})
	}
	for _, e := range data.evals {
		rows = append(rows, protectedRow{"eval_cases", e.ID})
	}
	return rows
}

func (data snapshotContentsData) recordIDs() []protectedRow {
	rows := data.protectedRows()
	for _, n := range data.nodes {
		rows = append(rows, protectedRow{"memory_nodes", n.ID})
	}
	for _, e := range data.edges {
		rows = append(rows, protectedRow{"memory_edges", e.ID})
	}
	for _, tomb := range data.tombs {
		rows = append(rows, protectedRow{"memory_tombstones", tomb.NodeID})
	}
	return rows
}

func restoreSnapshot(ctx context.Context, target *store.Store, file *os.File, size int64, m Manifest, data snapshotContentsData, opts RestoreOptions) (RestoreResult, error) {
	res := RestoreResult{SnapshotID: m.SnapshotID}
	has, err := target.HasLegacySnapshot(ctx, m.SnapshotID)
	if err != nil {
		return res, err
	}
	if has {
		res.SkippedReplay = true
		res.Warnings = append(res.Warnings, "已导入过相同快照，未新增重复记录。")
		return res, nil
	}
	if len(m.Attachments) > 0 {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return res, err
		}
		// Reverify the complete stream while writing attachment chunks inside
		// the same transaction as the snapshot marker and all other records.
		second, _, err := verifyArchiveFile(ctx, file, size, opts.Passphrase, func(_ Manifest, a store.LegacyAttachment, input io.Reader) error {
			_, inserted, err := target.PutLegacyAttachment(ctx, a, input)
			if inserted {
				res.RestoredAttachments++
			}
			return err
		})
		if err != nil {
			return res, err
		}
		if second.SnapshotID != m.SnapshotID || !slices.Equal(second.Files, m.Files) || !slices.Equal(second.Attachments, m.Attachments) {
			return res, ErrIntegrityMismatch
		}
	}

	protected := make(map[protectedRow]bool)
	for _, record := range data.protectedRows() {
		exists, err := record.exists(ctx, target)
		if err != nil {
			return res, err
		}
		protected[record] = exists
	}
	if p := data.persona; p.ID != "" && !protected[protectedRow{"personas", p.ID}] {
		if err := target.UpsertPersona(ctx, p); err != nil {
			return res, err
		}
	}
	projects, err := target.ListProjects(ctx)
	if err != nil {
		return res, err
	}
	projectByScope := make(map[string]string, len(projects))
	for _, p := range projects {
		projectByScope[p.Scope] = p.ID
	}
	for _, p := range data.projects {
		if protected[protectedRow{"projects", p.ID}] || projectByScope[p.Scope] != "" {
			continue
		}
		p.ResolveOnRestore = false
		if err := target.UpsertProject(ctx, p); err != nil {
			return res, err
		}
		projectByScope[p.Scope] = p.ID
	}
	for _, p := range data.policies {
		if protected[protectedRow{"policies", p.ID}] {
			continue
		}
		if err := target.UpsertPolicy(ctx, portablePolicy(p)); err != nil {
			return res, err
		}
	}

	for _, tomb := range data.tombs {
		if err := target.ApplyMemoryTombstone(ctx, tomb); err != nil {
			return res, err
		}
	}
	nodeIDs, err := mergeMemoryNodes(ctx, target, m.SnapshotID, data.nodes, opts, &res)
	if err != nil {
		return res, err
	}
	for _, e := range data.edges {
		from, to := nodeIDs[e.FromID], nodeIDs[e.ToID]
		if from == "" || to == "" {
			continue
		}
		if from != e.FromID || to != e.ToID {
			e.ID += "-from-" + m.SnapshotID
		}
		e.FromID, e.ToID = from, to
		exists, err := (protectedRow{"memory_edges", e.ID}).exists(ctx, target)
		if err != nil {
			return res, err
		}
		if exists {
			continue
		}
		if err := target.UpsertMemoryEdge(ctx, e); err != nil {
			return res, err
		}
		res.RestoredEdges++
	}

	taskScopes := make(map[string]string, len(data.tasks))
	for _, t := range data.tasks {
		if protected[protectedRow{"tasks", t.ID}] {
			existing, err := target.GetTask(ctx, t.ID)
			if err != nil {
				return res, err
			}
			if existing != nil && existing.Scope == t.Scope {
				taskScopes[t.ID] = t.Scope
			}
			continue
		}
		t = portableTask(t)
		if t.ProjectID != "" {
			t.ProjectID = projectByScope[t.Scope]
		}
		if err := target.UpsertTask(ctx, t); err != nil {
			return res, err
		}
		taskScopes[t.ID] = t.Scope
		res.RestoredTasks++
		res.PausedItems++
	}
	for _, a := range data.actions {
		scope, matched := taskScopes[a.TaskID]
		if !matched || protected[protectedRow{"actions", a.ID}] {
			continue
		}
		a = portableAction(a)
		if err := target.UpsertAction(ctx, a); err != nil {
			return res, err
		}
		if a.State == core.ActionUnknown {
			if err := target.UpsertWaitingItem(ctx, core.WaitingItem{
				ID: "review:" + a.ID, TaskID: a.TaskID, Scope: scope,
				Kind: "reconcile_receipt", Title: "恢复后需核实历史回执",
				Detail: fmt.Sprintf("操作 %s（%s）状态未知。", a.Operation, a.ID), CreatedAt: time.Now().UTC(),
			}); err != nil {
				return res, err
			}
		}
	}
	restoredArtifacts := make(map[string]bool)
	for _, a := range data.artifacts {
		if protected[protectedRow{"artifacts", a.ID}] {
			continue
		}
		if scope, matched := taskScopes[a.TaskID]; matched && scope != a.Scope {
			continue
		}
		if a.TaskID != "" {
			existing, err := target.GetTask(ctx, a.TaskID)
			if err != nil {
				return res, err
			}
			if existing != nil && existing.Scope != a.Scope {
				continue
			}
		}
		if err := target.UpsertArtifact(ctx, a); err != nil {
			return res, err
		}
		res.RestoredArts++
		restoredArtifacts[a.ID] = true
	}
	if err := writeArtifactHistory(ctx, target, data.history, restoredArtifacts); err != nil {
		return res, err
	}
	reg := skills.NewRegistry(target, nil)
	for _, sk := range data.skills {
		if protected[protectedRow{"skill_versions", sk.ID}] {
			continue
		}
		sk.SourcePath = ""
		sk.Enabled = false
		sk.ScriptsDisabled = true
		if err := reg.Upsert(ctx, sk); err != nil {
			return res, err
		}
		res.RestoredSkills++
	}
	for _, c := range data.evals {
		if protected[protectedRow{"eval_cases", c.ID}] {
			continue
		}
		if err := target.UpsertEvalCase(ctx, c); err != nil {
			return res, err
		}
		res.RestoredEvals++
	}

	total := res.RestoredNodes + res.RestoredEdges + res.RestoredTasks + res.RestoredSkills + res.RestoredArts + res.RestoredEvals + res.RestoredAttachments
	return res, target.RecordLegacySnapshot(ctx, m.SnapshotID, m.SourcePlatform, total)
}

func mergeMemoryNodes(ctx context.Context, target *store.Store, snapshotID string, nodes []core.MemoryNode, opts RestoreOptions, res *RestoreResult) (map[string]string, error) {
	mapped := make(map[string]string, len(nodes))
	for _, n := range nodes {
		forgotten, err := target.IsTombstoned(ctx, n.ID)
		if err != nil {
			return nil, err
		}
		sourceID, _ := n.Metadata["correction_episode_id"].(string)
		if sourceID != "" {
			forgottenSource, err := target.IsTombstoned(ctx, sourceID)
			if err != nil {
				return nil, err
			}
			forgotten = forgotten || forgottenSource
		}
		if forgotten && !opts.AllowResurrectForgotten {
			res.SkippedTomb++
			continue
		}
		existing, err := target.GetMemoryNode(ctx, n.ID)
		if err != nil {
			return nil, err
		}
		original := n.ID
		if existing != nil {
			sameScope := existing.Scope == n.Scope
			tracked := sameScope && existing.Confirmed && n.Confirmed && (n.Result == "confirmed_rule" || n.Title == "已确认规则" || n.Title == "用户确认规则")
			if sameScope && (existing.Text == n.Text || tracked) && existing.Version >= n.Version {
				mapped[original] = n.ID
				continue
			}
			if !sameScope || (opts.PreserveConflicts && existing.Text != n.Text && !tracked) {
				n.ID += "-from-" + snapshotID
				if collision, err := target.GetMemoryNode(ctx, n.ID); err != nil {
					return nil, err
				} else if collision != nil {
					return nil, fmt.Errorf("%w: conflicting restored memory identifier %s", ErrIntegrityMismatch, n.ID)
				}
				res.ConflictsKept = append(res.ConflictsKept, n.ID)
			}
		}
		if err := target.UpsertMemoryNode(ctx, n); err != nil {
			return nil, err
		}
		mapped[original] = n.ID
		res.RestoredNodes++
	}
	return mapped, nil
}
