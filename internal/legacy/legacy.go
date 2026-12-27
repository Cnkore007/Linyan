package legacy

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

const (
	FormatName           = "linyan.legacy"
	FormatVersion        = streamFormatVersion
	SupportedMajor       = "1"
	MaxUnpackedTotalSize = 128 * 1024 * 1024 // 128 MiB safety budget
)

var (
	ErrUnsupportedVersion = errors.New("legacy: unsupported archive major version")
	ErrIntegrityMismatch  = errors.New("legacy: manifest file length or SHA-256 mismatch")
	ErrUnsafePath         = errors.New("legacy: archive contains unsafe or duplicate path")
)

// Sensitive pattern scanner constructed via concatenation to avoid false-positive static scans.
var sensitivePatterns = []struct {
	label string
	re    *regexp.Regexp
}{
	{"私钥头", regexp.MustCompile("-----BEGIN " + `(?:[A-Z0-9 ]+ )?PRIVATE KEY-----`)},
	{"API 密钥", regexp.MustCompile(`\bsk-` + `(?:proj-|ant-)[A-Za-z0-9_-]{16,}\b`)},
	{"GitHub 令牌", regexp.MustCompile(`\b(?:gh` + `[pousr]_[A-Za-z0-9]{20,}|github_` + `pat_[A-Za-z0-9_]{20,})\b`)},
	{"Google API Key", regexp.MustCompile(`\bAI` + `za[0-9A-Za-z_-]{35}\b`)},
}

// ManifestFile records relative path, byte length, and SHA-256 digest.
type ManifestFile struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Manifest describes a portable .linyan snapshot archive.
type Manifest struct {
	Format          string                   `json:"format"`
	FormatVersion   string                   `json:"format_version"`
	SnapshotID      string                   `json:"snapshot_id"`
	CreatedAt       string                   `json:"created_at"`
	Scope           []string                 `json:"scope"`
	Encrypted       bool                     `json:"encrypted"`
	SourcePlatform  string                   `json:"source_platform"`
	TargetPlatforms []string                 `json:"target_platforms"`
	DefaultState    string                   `json:"default_state"`
	Files           []ManifestFile           `json:"files"`
	Attachments     []store.LegacyAttachment `json:"attachments,omitempty"`
}

// ExportOptions controls what gets packaged into a .linyan archive.
type ExportOptions struct {
	OutputPath string
	Passphrase string
	Scopes     []string // empty means all scopes
	SnapshotID string
	noReplace  bool
}

// ExportResult summarizes the generated snapshot.
type ExportResult struct {
	OutputPath string   `json:"output_path"`
	SnapshotID string   `json:"snapshot_id"`
	Encrypted  bool     `json:"encrypted"`
	Bytes      int64    `json:"bytes"`
	FileCount  int      `json:"file_count"`
	Warnings   []string `json:"warnings,omitempty"`
}

// InspectReport gives an offline preview before restoring.
type InspectReport struct {
	Format             string   `json:"format"`
	FormatVersion      string   `json:"format_version"`
	SnapshotID         string   `json:"snapshot_id"`
	CreatedAt          string   `json:"created_at"`
	SourcePlatform     string   `json:"source_platform"`
	Encrypted          bool     `json:"encrypted"`
	AlreadyImported    bool     `json:"already_imported"`
	NodeCount          int      `json:"node_count"`
	EdgeCount          int      `json:"edge_count"`
	TombstoneCount     int      `json:"tombstone_count"`
	SkillCount         int      `json:"skill_count"`
	TaskCount          int      `json:"task_count"`
	ReceiptCount       int      `json:"receipt_count"`
	AttachmentCount    int      `json:"attachment_count"`
	ArtifactCount      int      `json:"artifact_count"`
	EvalCaseCount      int      `json:"eval_case_count"`
	PolicyHistoryCount int      `json:"policy_history_count"`
	ReauthItems        []string `json:"reauth_items"`
	Conflicts          []string `json:"conflicts,omitempty"`
	Warnings           []string `json:"warnings,omitempty"`
}

// RestoreOptions controls offline conflict handling and tombstone preservation.
type RestoreOptions struct {
	Passphrase              string
	AllowResurrectForgotten bool
	PreserveConflicts       bool // true = keep both versions on conflict (never silent overwrite)
}

// RestoreResult reports exact restore counts.
type RestoreResult struct {
	SnapshotID          string   `json:"snapshot_id"`
	SkippedReplay       bool     `json:"skipped_duplicate_snapshot"`
	RestoredNodes       int      `json:"restored_nodes"`
	SkippedTomb         int      `json:"skipped_tombstoned"`
	RestoredEdges       int      `json:"restored_edges"`
	RestoredTasks       int      `json:"restored_tasks"`
	RestoredSkills      int      `json:"restored_skills"`
	RestoredAttachments int      `json:"restored_attachments"`
	RestoredArts        int      `json:"restored_artifacts"`
	RestoredEvals       int      `json:"restored_eval_cases"`
	PausedItems         int      `json:"paused_items"`
	PendingActions      int      `json:"pending_actions"` // Always 0 after safe restore!
	ConflictsKept       []string `json:"conflicts_kept,omitempty"`
	Warnings            []string `json:"warnings,omitempty"`
}

type archiveFile struct {
	path string
	data []byte
}

// Export generates a consistent, optionally AEAD-encrypted .linyan archive,
// writes to a temp file, re-reads to verify integrity, and atomically renames.
func Export(ctx context.Context, st *store.Store, opts ExportOptions) (ExportResult, error) {
	if opts.OutputPath == "" {
		return ExportResult{}, errors.New("legacy: output path required")
	}
	if err := rejectDatabaseDestination(st.Path(), opts.OutputPath); err != nil {
		return ExportResult{}, err
	}
	var manifest Manifest
	var files []archiveFile
	var warnings []string
	if err := st.Transaction(ctx, func(tx *store.Store) error {
		var err error
		manifest, files, warnings, err = snapshotContents(ctx, tx, opts)
		return err
	}); err != nil {
		return ExportResult{}, err
	}
	written, err := writeStreamArchive(ctx, st, opts, manifest, files)
	if err != nil {
		return ExportResult{}, err
	}
	return ExportResult{
		OutputPath: opts.OutputPath,
		SnapshotID: manifest.SnapshotID,
		Encrypted:  manifest.Encrypted,
		Bytes:      written,
		FileCount:  len(manifest.Files) + 1,
		Warnings:   warnings,
	}, nil
}

func rejectDatabaseDestination(databasePath, outputPath string) error {
	if databasePath == "" || databasePath == ":memory:" {
		return nil
	}
	output, err := filepath.Abs(outputPath)
	if err != nil {
		return err
	}
	target, statErr := os.Stat(output)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		database, err := filepath.Abs(databasePath + suffix)
		if err != nil {
			return err
		}
		info, _ := os.Stat(database)
		if output == database || (target != nil && info != nil && os.SameFile(target, info)) {
			return errors.New("legacy: backup destination is a live database file")
		}
	}
	return nil
}

func snapshotContents(ctx context.Context, st *store.Store, opts ExportOptions) (Manifest, []archiveFile, []string, error) {
	snapID := opts.SnapshotID
	if snapID == "" {
		snapID = store.NewID("snap")
	}
	scopeSet := make(map[string]bool)
	for _, s := range opts.Scopes {
		if s != "" {
			scopeSet[s] = true
		}
	}
	keepScope := func(sc string) bool {
		if len(scopeSet) == 0 {
			return true
		}
		return scopeSet[sc]
	}

	var files []archiveFile
	var warnings []string
	usedScopes := make(map[string]bool)

	addJSON := func(rel string, v any) error {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		files = append(files, archiveFile{path: rel, data: b})
		return nil
	}

	readme := "# 灵衍 · 传承离线备份\n\n系统不会导出已保存的凭据。个人内容及手动添加的附件可能包含敏感信息。\n恢复后所有任务与定时规则默认暂停，已提交外部操作绝不会自动重放。\n"
	files = append(files, archiveFile{path: "README.md", data: []byte(readme)})

	persona, err := st.GetDefaultPersona(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if persona != nil {
		if err := addJSON("profile/persona.json", persona); err != nil {
			return Manifest{}, nil, nil, err
		}
	}

	projects, err := st.ListProjects(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptProjects []core.Project
	for _, p := range projects {
		if keepScope(p.Scope) {
			keptProjects = append(keptProjects, p)
			usedScopes[p.Scope] = true
		}
	}
	if err := addJSON("workspace/projects.json", keptProjects); err != nil {
		return Manifest{}, nil, nil, err
	}

	pols, err := st.ListPolicies(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptPols []core.Policy
	for _, p := range pols {
		if keepScope(p.Scope) {
			// Strip any allowed outbound flags on export? Keep user constraints as-is;
			// runtime re-confirms grants on restore.
			keptPols = append(keptPols, p)
		}
	}
	if err := addJSON("preferences/policies.json", keptPols); err != nil {
		return Manifest{}, nil, nil, err
	}

	// Export append-only policy audit history if policy_history exists.
	var polHistory []policy.PolicyHistoryEntry
	if rows, err := st.Queries().QueryContext(ctx, `SELECT DISTINCT scope FROM policy_history ORDER BY scope ASC`); err == nil {
		var scopes []string
		for rows.Next() {
			var sc string
			if scanErr := rows.Scan(&sc); scanErr == nil && keepScope(sc) {
				scopes = append(scopes, sc)
			}
		}
		_ = rows.Close()
		for _, sc := range scopes {
			if entries, err := policy.QueryPolicyHistory(ctx, st.Queries(), sc); err == nil {
				polHistory = append(polHistory, entries...)
			}
		}
	}
	if len(polHistory) > 0 {
		if err := addJSON("preferences/policy_history.json", polHistory); err != nil {
			return Manifest{}, nil, nil, err
		}
	}

	allNodes, err := st.ListMemoryNodes(ctx, "")
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptNodes []core.MemoryNode
	nodeIDs := make(map[string]bool)
	for _, n := range allNodes {
		if keepScope(n.Scope) {
			keptNodes = append(keptNodes, n)
			nodeIDs[n.ID] = true
			usedScopes[n.Scope] = true
			warnings = append(warnings, scanSensitive("memory:"+n.ID, n.Text)...)
		}
	}
	if err := addJSON("memory/nodes.json", keptNodes); err != nil {
		return Manifest{}, nil, nil, err
	}

	allEdges, err := st.ListMemoryEdges(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptEdges []core.MemoryEdge
	for _, e := range allEdges {
		if nodeIDs[e.FromID] && nodeIDs[e.ToID] {
			keptEdges = append(keptEdges, e)
		}
	}
	if err := addJSON("memory/edges.json", keptEdges); err != nil {
		return Manifest{}, nil, nil, err
	}

	tombs, err := st.ListTombstones(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if err := addJSON("memory/tombstones.json", tombs); err != nil {
		return Manifest{}, nil, nil, err
	}

	// Export tasks coerced to safe "paused" default state on restore.
	allTasks, err := st.ListTasks(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptTasks []core.Task
	taskIDs := make(map[string]bool)
	for _, t := range allTasks {
		if keepScope(t.Scope) {
			cp := t
			cp.Status = core.TaskStatusPaused
			keptTasks = append(keptTasks, cp)
			taskIDs[t.ID] = true
			usedScopes[t.Scope] = true
		}
	}
	if err := addJSON("workflows/queue.json", keptTasks); err != nil {
		return Manifest{}, nil, nil, err
	}

	// Export receipts with replay explicitly disabled.
	allActions, err := st.ListAllActions(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptActions []core.Action
	for _, a := range allActions {
		if taskIDs[a.TaskID] {
			cp := a
			cp.Replayable = false
			keptActions = append(keptActions, cp)
		}
	}
	if err := addJSON("workflows/receipts.json", keptActions); err != nil {
		return Manifest{}, nil, nil, err
	}

	// Export artifacts safely with content scan.
	allArts, err := st.ListAllArtifacts(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptArts []core.Artifact
	for _, a := range allArts {
		if keepScope(a.Scope) {
			keptArts = append(keptArts, a)
			warnings = append(warnings, scanSensitive("artifact:"+a.ID, a.Content)...)
		}
	}
	if err := addJSON("artifacts/index.json", keptArts); err != nil {
		return Manifest{}, nil, nil, err
	}

	// Export portable SKILL.md metadata/bodies with scripts strictly disabled.
	reg := skills.NewRegistry(st, nil)
	allSkills, err := reg.ListAll(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptSkills []skills.Skill
	for _, sk := range allSkills {
		sk.ScriptsDisabled = true
		keptSkills = append(keptSkills, sk)
		md := fmt.Sprintf("---\nname: %s\nversion: %s\ndescription: %s\nscope: %s\noffline_capable: %t\n---\n\n%s\n",
			sk.Name, sk.Version, sk.Description, sk.Scope, sk.OfflineCapable, sk.Body)
		files = append(files, archiveFile{path: fmt.Sprintf("skills/%s/SKILL.md", sk.ID), data: []byte(md)})
	}
	if err := addJSON("skills/index.json", keptSkills); err != nil {
		return Manifest{}, nil, nil, err
	}

	// Export portable regression eval cases (evaluation/cases.json).
	evalCases, err := st.ListEvalCases(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if err := addJSON("evaluation/cases.json", evalCases); err != nil {
		return Manifest{}, nil, nil, err
	}

	// Connection requirements record NO credentials, only reauthorization reminders.
	reqs := []map[string]any{
		{
			"id":     "reauth-services",
			"need":   "恢复后请在新设备重新确认云服务授权与本地目录路径",
			"state":  "requires_reauthorization",
			"grants": []string{},
		},
	}
	if err := addJSON("connections/requirements.json", reqs); err != nil {
		return Manifest{}, nil, nil, err
	}

	// Sort files deterministically and compute manifest checksums.
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })
	var mFiles []ManifestFile
	for _, f := range files {
		sum := sha256.Sum256(f.data)
		mFiles = append(mFiles, ManifestFile{
			Path:   f.path,
			Bytes:  int64(len(f.data)),
			SHA256: hex.EncodeToString(sum[:]),
		})
	}
	var scopesList []string
	for sc := range usedScopes {
		scopesList = append(scopesList, sc)
	}
	sort.Strings(scopesList)

	manifest := Manifest{
		Format:          FormatName,
		FormatVersion:   FormatVersion,
		SnapshotID:      snapID,
		CreatedAt:       time.Now().UTC().Format(time.RFC3339),
		Scope:           scopesList,
		Encrypted:       opts.Passphrase != "",
		SourcePlatform:  runtime.GOOS + "/" + runtime.GOARCH,
		TargetPlatforms: []string{"darwin", "windows", "linux"},
		DefaultState:    "paused",
		Files:           mFiles,
	}
	attachments, err := st.ListLegacyAttachments(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	// Attachments are global personal files. Explicit project filters must not
	// accidentally disclose them in a project-specific export.
	if keepScope(string(core.ScopePersonal)) && len(attachments) > 0 {
		if !usedScopes[string(core.ScopePersonal)] {
			manifest.Scope = append(manifest.Scope, string(core.ScopePersonal))
			sort.Strings(manifest.Scope)
		}
		manifest.Attachments = attachments
		for _, a := range attachments {
			manifest.Files = append(manifest.Files, ManifestFile{Path: attachmentPrefix + a.ID, Bytes: a.Bytes, SHA256: a.SHA256})
		}
	}
	if _, _, err := streamManifestEntries(manifest); err != nil {
		return Manifest{}, nil, nil, err
	}
	return manifest, files, warnings, nil
}

// Inspect reads and verifies a .linyan archive offline without mutating targetStore.
func Inspect(ctx context.Context, archivePath, passphrase string, targetStore *store.Store) (InspectReport, error) {
	m, fileMap, err := readAndVerifyArchive(ctx, archivePath, passphrase, nil)
	if err != nil {
		return InspectReport{}, err
	}

	rep := InspectReport{
		Format:          m.Format,
		FormatVersion:   m.FormatVersion,
		SnapshotID:      m.SnapshotID,
		CreatedAt:       m.CreatedAt,
		SourcePlatform:  m.SourcePlatform,
		Encrypted:       m.Encrypted,
		AttachmentCount: len(m.Attachments),
		ReauthItems:     []string{"所有外部服务授权需在新设备重新确认", "所有脚本/插件默认禁用，待人工复核", "所有定时与未完任务恢复后默认暂停"},
	}

	var nodes []core.MemoryNode
	if b, ok := fileMap["memory/nodes.json"]; ok {
		_ = json.Unmarshal(b, &nodes)
		rep.NodeCount = len(nodes)
		for _, n := range nodes {
			rep.Warnings = append(rep.Warnings, scanSensitive("memory:"+n.ID, n.Text)...)
		}
	}
	var edges []core.MemoryEdge
	if b, ok := fileMap["memory/edges.json"]; ok {
		_ = json.Unmarshal(b, &edges)
		rep.EdgeCount = len(edges)
	}
	var tombs []core.MemoryTombstone
	if b, ok := fileMap["memory/tombstones.json"]; ok {
		_ = json.Unmarshal(b, &tombs)
		rep.TombstoneCount = len(tombs)
	}
	var sks []skills.Skill
	if b, ok := fileMap["skills/index.json"]; ok {
		_ = json.Unmarshal(b, &sks)
		rep.SkillCount = len(sks)
	}
	var tasks []core.Task
	if b, ok := fileMap["workflows/queue.json"]; ok {
		_ = json.Unmarshal(b, &tasks)
		rep.TaskCount = len(tasks)
	}
	var acts []core.Action
	if b, ok := fileMap["workflows/receipts.json"]; ok {
		_ = json.Unmarshal(b, &acts)
		rep.ReceiptCount = len(acts)
	}
	var arts []core.Artifact
	if b, ok := fileMap["artifacts/index.json"]; ok {
		_ = json.Unmarshal(b, &arts)
		rep.ArtifactCount = len(arts)
	}
	var evals []store.EvalCaseRecord
	if b, ok := fileMap["evaluation/cases.json"]; ok {
		_ = json.Unmarshal(b, &evals)
		rep.EvalCaseCount = len(evals)
	}
	var polHist []policy.PolicyHistoryEntry
	if b, ok := fileMap["preferences/policy_history.json"]; ok {
		_ = json.Unmarshal(b, &polHist)
		rep.PolicyHistoryCount = len(polHist)
	}

	if targetStore != nil {
		if has, _ := targetStore.HasLegacySnapshot(ctx, m.SnapshotID); has {
			rep.AlreadyImported = true
		}
		for _, n := range nodes {
			if ex, _ := targetStore.GetMemoryNode(ctx, n.ID); ex != nil && ex.Text != n.Text {
				rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("记忆冲突: %s（默认保留两版）", n.ID))
			}
		}
	}
	return rep, nil
}

// Restore validates and imports a .linyan archive idempotently into targetStore.
// Preserves tombstones, forces paused states, disables scripts, and NEVER replays actions.
func Restore(ctx context.Context, targetStore *store.Store, archivePath string, opts RestoreOptions) (RestoreResult, error) {
	file, info, err := openRegularFile(archivePath)
	if err != nil {
		return RestoreResult{}, err
	}
	defer file.Close()
	manifest, files, err := verifyArchiveFile(ctx, file, info.Size(), opts.Passphrase, nil)
	if err != nil {
		return RestoreResult{}, err
	}
	var result RestoreResult
	err = targetStore.Transaction(ctx, func(tx *store.Store) error {
		var err error
		result, err = restoreSnapshot(ctx, tx, file, info.Size(), manifest, files, opts)
		return err
	})
	if err != nil {
		return RestoreResult{}, err
	}
	return result, nil
}

func restoreSnapshot(ctx context.Context, targetStore *store.Store, file *os.File, size int64, m Manifest, fileMap map[string][]byte, opts RestoreOptions) (RestoreResult, error) {
	res := RestoreResult{SnapshotID: m.SnapshotID}
	has, err := targetStore.HasLegacySnapshot(ctx, m.SnapshotID)
	if err != nil {
		return RestoreResult{}, err
	}
	if has {
		res.SkippedReplay = true
		res.Warnings = append(res.Warnings, "已导入过相同快照，未新增重复记录。")
		return res, nil
	}
	if len(m.Attachments) > 0 {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return RestoreResult{}, err
		}
		// Verify the same stream again, including its final tag, while staging
		// attachments. A file modified since preflight rolls back the transaction.
		second, _, err := verifyArchiveFile(ctx, file, size, opts.Passphrase, func(_ Manifest, a store.LegacyAttachment, input io.Reader) error {
			_, inserted, err := targetStore.PutLegacyAttachment(ctx, a, input)
			if inserted {
				res.RestoredAttachments++
			}
			return err
		})
		if err != nil {
			return RestoreResult{}, err
		}
		if second.SnapshotID != m.SnapshotID || !slices.Equal(second.Files, m.Files) || !slices.Equal(second.Attachments, m.Attachments) {
			return RestoreResult{}, ErrIntegrityMismatch
		}
	}

	if b, ok := fileMap["profile/persona.json"]; ok {
		var p core.Persona
		if err := json.Unmarshal(b, &p); err == nil && p.ID != "" {
			if err := targetStore.UpsertPersona(ctx, p); err != nil {
				return res, err
			}
		}
	}
	if b, ok := fileMap["workspace/projects.json"]; ok {
		var projects []core.Project
		if err := json.Unmarshal(b, &projects); err == nil {
			for _, pr := range projects {
				if err := targetStore.UpsertProject(ctx, pr); err != nil {
					return res, err
				}
			}
		}
	}
	if b, ok := fileMap["preferences/policies.json"]; ok {
		var pols []core.Policy
		if err := json.Unmarshal(b, &pols); err == nil {
			for _, pol := range pols {
				// Restore constraints safely; never silently re-enable uploads or paid calls on a new machine.
				pol.AllowUpload = false
				pol.AllowPaidCall = false
				pol.AllowDownload = false
				if err := targetStore.UpsertPolicy(ctx, pol); err != nil {
					return res, err
				}
			}
		}
	}

	// Import incoming tombstones first so deleted items remain deleted.
	if b, ok := fileMap["memory/tombstones.json"]; ok {
		var tombs []core.MemoryTombstone
		if err := json.Unmarshal(b, &tombs); err == nil {
			for _, tb := range tombs {
				if err := targetStore.InsertTombstone(ctx, tb); err != nil {
					return res, err
				}
			}
		}
	}

	if b, ok := fileMap["memory/nodes.json"]; ok {
		var nodes []core.MemoryNode
		if err := json.Unmarshal(b, &nodes); err == nil {
			for _, n := range nodes {
				if !opts.AllowResurrectForgotten {
					if tomb, _ := targetStore.IsTombstoned(ctx, n.ID); tomb {
						res.SkippedTomb++
						continue
					}
				}
				if ex, _ := targetStore.GetMemoryNode(ctx, n.ID); ex != nil {
					if ex.Text == n.Text && ex.Version >= n.Version {
						continue
					}
					if opts.PreserveConflicts && ex.Text != n.Text {
						altID := n.ID + "-from-" + m.SnapshotID
						n.ID = altID
						res.ConflictsKept = append(res.ConflictsKept, altID)
					}
				}
				if err := targetStore.UpsertMemoryNode(ctx, n); err != nil {
					return res, err
				}
				res.RestoredNodes++
			}
		}
	}

	if b, ok := fileMap["memory/edges.json"]; ok {
		var edges []core.MemoryEdge
		if err := json.Unmarshal(b, &edges); err == nil {
			for _, e := range edges {
				from, err := targetStore.GetMemoryNode(ctx, e.FromID)
				if err != nil {
					return res, err
				}
				to, err := targetStore.GetMemoryNode(ctx, e.ToID)
				if err != nil {
					return res, err
				}
				if from == nil || to == nil {
					continue
				}
				if err := targetStore.UpsertMemoryEdge(ctx, e); err != nil {
					return res, err
				}
				res.RestoredEdges++
			}
		}
	}

	if b, ok := fileMap["workflows/queue.json"]; ok {
		var tasks []core.Task
		if err := json.Unmarshal(b, &tasks); err == nil {
			for _, t := range tasks {
				t.Status = core.TaskStatusPaused
				if err := targetStore.UpsertTask(ctx, t); err != nil {
					return res, err
				}
				res.RestoredTasks++
				res.PausedItems++
			}
		}
	}

	if b, ok := fileMap["workflows/receipts.json"]; ok {
		var acts []core.Action
		if err := json.Unmarshal(b, &acts); err == nil {
			for _, a := range acts {
				a.Replayable = false
				if err := targetStore.UpsertAction(ctx, a); err != nil {
					return res, err
				}
				if a.State == core.ActionUnknown {
					if err := targetStore.UpsertWaitingItem(ctx, core.WaitingItem{
						ID:        store.NewID("wait"),
						TaskID:    a.TaskID,
						Scope:     string(core.ScopePersonal),
						Kind:      "reconcile_receipt",
						Title:     "恢复后需先核实未知状态的历史回执",
						Detail:    fmt.Sprintf("操作 %s（%s）状态未知，不会自动重放。", a.Operation, a.ID),
						CreatedAt: time.Now().UTC(),
					}); err != nil {
						return res, err
					}
				}
			}
		}
	}

	if b, ok := fileMap["artifacts/index.json"]; ok {
		var arts []core.Artifact
		if err := json.Unmarshal(b, &arts); err == nil {
			for _, a := range arts {
				if err := targetStore.UpsertArtifact(ctx, a); err != nil {
					return res, err
				}
				res.RestoredArts++
			}
		}
	}

	if b, ok := fileMap["skills/index.json"]; ok {
		reg := skills.NewRegistry(targetStore, nil)
		var sks []skills.Skill
		if err := json.Unmarshal(b, &sks); err == nil {
			for _, sk := range sks {
				sk.ScriptsDisabled = true
				if err := reg.Upsert(ctx, sk); err != nil {
					return res, err
				}
				res.RestoredSkills++
			}
		}
	}

	if b, ok := fileMap["evaluation/cases.json"]; ok {
		var evals []store.EvalCaseRecord
		if err := json.Unmarshal(b, &evals); err == nil {
			for _, c := range evals {
				if err := targetStore.UpsertEvalCase(ctx, c); err != nil {
					return res, err
				}
				res.RestoredEvals++
			}
		}
	}

	totalItems := res.RestoredNodes + res.RestoredEdges + res.RestoredTasks + res.RestoredSkills + res.RestoredArts + res.RestoredEvals + res.RestoredAttachments
	if err := targetStore.RecordLegacySnapshot(ctx, m.SnapshotID, m.SourcePlatform, totalItems); err != nil {
		return res, err
	}
	return res, nil
}

func verifyLegacyEntries(ctx context.Context, zr *zip.Reader) (Manifest, map[string][]byte, error) {
	seen := make(map[string]bool)
	fileMap := make(map[string][]byte)
	var totalUnpacked int64

	for _, f := range zr.File {
		name := f.Name
		if !isSafeArchivePath(name) {
			return Manifest{}, nil, fmt.Errorf("%w: %s", ErrUnsafePath, name)
		}
		if !f.Mode().IsRegular() {
			return Manifest{}, nil, fmt.Errorf("%w: symlink not allowed: %s", ErrUnsafePath, name)
		}
		if seen[name] {
			return Manifest{}, nil, fmt.Errorf("%w: duplicate entry: %s", ErrUnsafePath, name)
		}
		seen[name] = true

		rc, err := f.Open()
		if err != nil {
			return Manifest{}, nil, err
		}
		limited := io.LimitReader(contextReader{ctx, rc}, MaxUnpackedTotalSize-totalUnpacked+1)
		data, err := io.ReadAll(limited)
		_ = rc.Close()
		if err != nil {
			return Manifest{}, nil, err
		}
		totalUnpacked += int64(len(data))
		if totalUnpacked > MaxUnpackedTotalSize {
			return Manifest{}, nil, errors.New("legacy: archive exceeds unpacked size budget")
		}
		fileMap[name] = data
	}

	mRaw, ok := fileMap["manifest.json"]
	if !ok {
		return Manifest{}, nil, fmt.Errorf("%w: missing manifest.json", ErrBadArchive)
	}
	var m Manifest
	if err := json.Unmarshal(mRaw, &m); err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: bad manifest json: %v", ErrBadArchive, err)
	}
	if m.SnapshotID == "" || len(m.Attachments) > 0 {
		return Manifest{}, nil, ErrBadArchive
	}
	if m.FormatVersion != "" {
		major, _, _ := strings.Cut(m.FormatVersion, ".")
		if (major != SupportedMajor && major != "0") || m.FormatVersion == streamFormatVersion {
			return Manifest{}, nil, fmt.Errorf("%w: version %s", ErrUnsupportedVersion, m.FormatVersion)
		}
	}

	// Pass only manifest-verified entries to the import code.
	verified := make(map[string][]byte, len(m.Files))
	for _, mf := range m.Files {
		if _, duplicate := verified[mf.Path]; duplicate || !isSafeArchivePath(mf.Path) || mf.Path == "manifest.json" {
			return Manifest{}, nil, fmt.Errorf("%w: manifest path %s", ErrUnsafePath, mf.Path)
		}
		data, exists := fileMap[mf.Path]
		if !exists {
			return Manifest{}, nil, fmt.Errorf("%w: missing file %s", ErrIntegrityMismatch, mf.Path)
		}
		if int64(len(data)) != mf.Bytes {
			return Manifest{}, nil, fmt.Errorf("%w: size mismatch for %s", ErrIntegrityMismatch, mf.Path)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != mf.SHA256 {
			return Manifest{}, nil, fmt.Errorf("%w: sha256 mismatch for %s", ErrIntegrityMismatch, mf.Path)
		}
		verified[mf.Path] = data
	}
	return m, verified, nil
}

func isSafeArchivePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsAny(p, "\x00:") {
		return false
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return false
	}
	return cleaned == p
}

func scanSensitive(ref, text string) []string {
	var warns []string
	for _, sp := range sensitivePatterns {
		if sp.re.MatchString(text) {
			warns = append(warns, fmt.Sprintf("%s 可能包含敏感信息（%s），请导出前核对", ref, sp.label))
		}
	}
	return warns
}
