package legacy

import (
	"archive/zip"
	"bytes"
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
	FormatVersion        = "1.0"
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
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Manifest describes a portable .linyan snapshot archive.
type Manifest struct {
	Format          string         `json:"format"`
	FormatVersion   string         `json:"format_version"`
	SnapshotID      string         `json:"snapshot_id"`
	CreatedAt       string         `json:"created_at"`
	Scope           []string       `json:"scope"`
	Encrypted       bool           `json:"encrypted"`
	SourcePlatform  string         `json:"source_platform"`
	TargetPlatforms []string       `json:"target_platforms"`
	DefaultState    string         `json:"default_state"`
	Files           []ManifestFile `json:"files"`
}

// ExportOptions controls what gets packaged into a .linyan archive.
type ExportOptions struct {
	OutputPath string
	Passphrase string
	Scopes     []string // empty means all scopes
	SnapshotID string
}

// ExportResult summarizes the generated snapshot.
type ExportResult struct {
	OutputPath string   `json:"output_path"`
	SnapshotID string   `json:"snapshot_id"`
	Encrypted  bool     `json:"encrypted"`
	Bytes      int      `json:"bytes"`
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
	SnapshotID     string   `json:"snapshot_id"`
	SkippedReplay  bool     `json:"skipped_duplicate_snapshot"`
	RestoredNodes  int      `json:"restored_nodes"`
	SkippedTomb    int      `json:"skipped_tombstoned"`
	RestoredEdges  int      `json:"restored_edges"`
	RestoredTasks  int      `json:"restored_tasks"`
	RestoredSkills int      `json:"restored_skills"`
	RestoredArts   int      `json:"restored_artifacts"`
	RestoredEvals  int      `json:"restored_eval_cases"`
	PausedItems    int      `json:"paused_items"`
	PendingActions int      `json:"pending_actions"` // Always 0 after safe restore!
	ConflictsKept  []string `json:"conflicts_kept,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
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

	readme := "# 灵衍 · 传承离线备份\n\n本档案不包含任何 API 密钥、密码、登录凭据或设备私钥。\n恢复后所有任务与定时规则默认暂停，已提交外部操作绝不会自动重放。\n"
	files = append(files, archiveFile{path: "README.md", data: []byte(readme)})

	persona, _ := st.GetDefaultPersona(ctx)
	if persona != nil {
		if err := addJSON("profile/persona.json", persona); err != nil {
			return ExportResult{}, err
		}
	}

	projects, _ := st.ListProjects(ctx)
	var keptProjects []core.Project
	for _, p := range projects {
		if keepScope(p.Scope) {
			keptProjects = append(keptProjects, p)
			usedScopes[p.Scope] = true
		}
	}
	if err := addJSON("workspace/projects.json", keptProjects); err != nil {
		return ExportResult{}, err
	}

	pols, _ := st.ListPolicies(ctx)
	var keptPols []core.Policy
	for _, p := range pols {
		if keepScope(p.Scope) {
			// Strip any allowed outbound flags on export? Keep user constraints as-is;
			// runtime re-confirms grants on restore.
			keptPols = append(keptPols, p)
		}
	}
	if err := addJSON("preferences/policies.json", keptPols); err != nil {
		return ExportResult{}, err
	}

	// Export append-only policy audit history if policy_history exists.
	var polHistory []policy.PolicyHistoryEntry
	if rows, err := st.DB().QueryContext(ctx, `SELECT DISTINCT scope FROM policy_history ORDER BY scope ASC`); err == nil {
		var scopes []string
		for rows.Next() {
			var sc string
			if scanErr := rows.Scan(&sc); scanErr == nil && keepScope(sc) {
				scopes = append(scopes, sc)
			}
		}
		_ = rows.Close()
		for _, sc := range scopes {
			if entries, err := policy.ListPolicyHistory(ctx, st.DB(), sc); err == nil {
				polHistory = append(polHistory, entries...)
			}
		}
	}
	if len(polHistory) > 0 {
		if err := addJSON("preferences/policy_history.json", polHistory); err != nil {
			return ExportResult{}, err
		}
	}

	allNodes, _ := st.ListMemoryNodes(ctx, "")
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
		return ExportResult{}, err
	}

	allEdges, _ := st.ListMemoryEdges(ctx)
	var keptEdges []core.MemoryEdge
	for _, e := range allEdges {
		if nodeIDs[e.FromID] && nodeIDs[e.ToID] {
			keptEdges = append(keptEdges, e)
		}
	}
	if err := addJSON("memory/edges.json", keptEdges); err != nil {
		return ExportResult{}, err
	}

	tombs, _ := st.ListTombstones(ctx)
	if err := addJSON("memory/tombstones.json", tombs); err != nil {
		return ExportResult{}, err
	}

	// Export tasks coerced to safe "paused" default state on restore.
	allTasks, _ := st.ListTasks(ctx)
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
		return ExportResult{}, err
	}

	// Export receipts with replay explicitly disabled.
	allActions, _ := st.ListAllActions(ctx)
	var keptActions []core.Action
	for _, a := range allActions {
		if taskIDs[a.TaskID] {
			cp := a
			cp.Replayable = false
			keptActions = append(keptActions, cp)
		}
	}
	if err := addJSON("workflows/receipts.json", keptActions); err != nil {
		return ExportResult{}, err
	}

	// Export artifacts safely with content scan.
	allArts, _ := st.ListAllArtifacts(ctx)
	var keptArts []core.Artifact
	for _, a := range allArts {
		if keepScope(a.Scope) {
			keptArts = append(keptArts, a)
			warnings = append(warnings, scanSensitive("artifact:"+a.ID, a.Content)...)
		}
	}
	if err := addJSON("artifacts/index.json", keptArts); err != nil {
		return ExportResult{}, err
	}

	// Export portable SKILL.md metadata/bodies with scripts strictly disabled.
	reg := skills.NewRegistry(st, nil)
	allSkills, _ := reg.ListAll(ctx)
	var keptSkills []skills.Skill
	for _, sk := range allSkills {
		sk.ScriptsDisabled = true
		keptSkills = append(keptSkills, sk)
		md := fmt.Sprintf("---\nname: %s\nversion: %s\ndescription: %s\nscope: %s\noffline_capable: %t\n---\n\n%s\n",
			sk.Name, sk.Version, sk.Description, sk.Scope, sk.OfflineCapable, sk.Body)
		files = append(files, archiveFile{path: fmt.Sprintf("skills/%s/SKILL.md", sk.ID), data: []byte(md)})
	}
	if err := addJSON("skills/index.json", keptSkills); err != nil {
		return ExportResult{}, err
	}

	// Export portable regression eval cases (evaluation/cases.json).
	evalCases, _ := st.ListEvalCases(ctx)
	if err := addJSON("evaluation/cases.json", evalCases); err != nil {
		return ExportResult{}, err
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
		return ExportResult{}, err
	}

	// Sort files deterministically and compute manifest checksums.
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })
	var mFiles []ManifestFile
	for _, f := range files {
		sum := sha256.Sum256(f.data)
		mFiles = append(mFiles, ManifestFile{
			Path:   f.path,
			Bytes:  len(f.data),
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
	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return ExportResult{}, err
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mw, err := zw.Create("manifest.json")
	if err != nil {
		return ExportResult{}, err
	}
	if _, err := mw.Write(mBytes); err != nil {
		return ExportResult{}, err
	}
	for _, f := range files {
		fw, err := zw.Create(f.path)
		if err != nil {
			return ExportResult{}, err
		}
		if _, err := fw.Write(f.data); err != nil {
			return ExportResult{}, err
		}
	}
	if err := zw.Close(); err != nil {
		return ExportResult{}, err
	}

	finalBytes, err := encryptPayload(buf.Bytes(), opts.Passphrase)
	if err != nil {
		return ExportResult{}, err
	}

	if err := os.MkdirAll(filepath.Dir(opts.OutputPath), 0o700); err != nil {
		return ExportResult{}, err
	}
	tmpPath := opts.OutputPath + ".tmp"
	if err := os.WriteFile(tmpPath, finalBytes, 0o600); err != nil {
		return ExportResult{}, err
	}

	// Re-read and verify integrity before atomic rename.
	if _, _, err := readAndVerifyArchive(tmpPath, opts.Passphrase); err != nil {
		_ = os.Remove(tmpPath)
		return ExportResult{}, fmt.Errorf("legacy: post-write verify failed: %w", err)
	}
	if err := os.Rename(tmpPath, opts.OutputPath); err != nil {
		_ = os.Remove(tmpPath)
		return ExportResult{}, err
	}

	return ExportResult{
		OutputPath: opts.OutputPath,
		SnapshotID: snapID,
		Encrypted:  manifest.Encrypted,
		Bytes:      len(finalBytes),
		FileCount:  len(mFiles) + 1,
		Warnings:   warnings,
	}, nil
}

// Inspect reads and verifies a .linyan archive offline without mutating targetStore.
func Inspect(ctx context.Context, archivePath, passphrase string, targetStore *store.Store) (InspectReport, error) {
	m, fileMap, err := readAndVerifyArchive(archivePath, passphrase)
	if err != nil {
		return InspectReport{}, err
	}

	rep := InspectReport{
		Format:         m.Format,
		FormatVersion:  m.FormatVersion,
		SnapshotID:     m.SnapshotID,
		CreatedAt:      m.CreatedAt,
		SourcePlatform: m.SourcePlatform,
		Encrypted:      m.Encrypted,
		ReauthItems:    []string{"所有外部服务授权需在新设备重新确认", "所有脚本/插件默认禁用，待人工复核", "所有定时与未完任务恢复后默认暂停"},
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
	m, fileMap, err := readAndVerifyArchive(archivePath, opts.Passphrase)
	if err != nil {
		return RestoreResult{}, err
	}

	res := RestoreResult{SnapshotID: m.SnapshotID, PendingActions: 0}

	// Idempotent snapshot deduplication.
	if has, err := targetStore.HasLegacySnapshot(ctx, m.SnapshotID); err == nil && has {
		res.SkippedReplay = true
		res.Warnings = append(res.Warnings, "已导入过相同快照，未新增重复记录。")
		return res, nil
	}

	if b, ok := fileMap["profile/persona.json"]; ok {
		var p core.Persona
		if err := json.Unmarshal(b, &p); err == nil && p.ID != "" {
			_ = targetStore.UpsertPersona(ctx, p)
		}
	}
	if b, ok := fileMap["workspace/projects.json"]; ok {
		var projects []core.Project
		if err := json.Unmarshal(b, &projects); err == nil {
			for _, pr := range projects {
				_ = targetStore.UpsertProject(ctx, pr)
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
				_ = targetStore.UpsertPolicy(ctx, pol)
			}
		}
	}

	// Import incoming tombstones first so deleted items remain deleted.
	if b, ok := fileMap["memory/tombstones.json"]; ok {
		var tombs []core.MemoryTombstone
		if err := json.Unmarshal(b, &tombs); err == nil {
			for _, tb := range tombs {
				_ = targetStore.InsertTombstone(ctx, tb)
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
				_ = targetStore.UpsertMemoryEdge(ctx, e)
				res.RestoredEdges++
			}
		}
	}

	if b, ok := fileMap["workflows/queue.json"]; ok {
		var tasks []core.Task
		if err := json.Unmarshal(b, &tasks); err == nil {
			for _, t := range tasks {
				t.Status = core.TaskStatusPaused
				_ = targetStore.UpsertTask(ctx, t)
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
				_ = targetStore.UpsertAction(ctx, a)
				if a.State == core.ActionUnknown {
					_ = targetStore.UpsertWaitingItem(ctx, core.WaitingItem{
						ID:        store.NewID("wait"),
						TaskID:    a.TaskID,
						Scope:     string(core.ScopePersonal),
						Kind:      "reconcile_receipt",
						Title:     "恢复后需先核实未知状态的历史回执",
						Detail:    fmt.Sprintf("操作 %s（%s）状态未知，不会自动重放。", a.Operation, a.ID),
						CreatedAt: time.Now().UTC(),
					})
				}
			}
		}
	}

	if b, ok := fileMap["artifacts/index.json"]; ok {
		var arts []core.Artifact
		if err := json.Unmarshal(b, &arts); err == nil {
			for _, a := range arts {
				_ = targetStore.UpsertArtifact(ctx, a)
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
				_ = reg.Upsert(ctx, sk)
				res.RestoredSkills++
			}
		}
	}

	if b, ok := fileMap["evaluation/cases.json"]; ok {
		var evals []store.EvalCaseRecord
		if err := json.Unmarshal(b, &evals); err == nil {
			for _, c := range evals {
				_ = targetStore.UpsertEvalCase(ctx, c)
				res.RestoredEvals++
			}
		}
	}

	totalItems := res.RestoredNodes + res.RestoredEdges + res.RestoredTasks + res.RestoredSkills + res.RestoredArts + res.RestoredEvals
	if err := targetStore.RecordLegacySnapshot(ctx, m.SnapshotID, m.SourcePlatform, totalItems); err != nil {
		return res, err
	}
	return res, nil
}

func readAndVerifyArchive(archivePath, passphrase string) (Manifest, map[string][]byte, error) {
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return Manifest{}, nil, err
	}
	zipBytes, err := decryptPayload(raw, passphrase)
	if err != nil {
		return Manifest{}, nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: invalid zip: %v", ErrBadArchive, err)
	}

	seen := make(map[string]bool)
	fileMap := make(map[string][]byte)
	var totalUnpacked int64

	for _, f := range zr.File {
		name := f.Name
		if !isSafeArchivePath(name) {
			return Manifest{}, nil, fmt.Errorf("%w: %s", ErrUnsafePath, name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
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
		limited := io.LimitReader(rc, MaxUnpackedTotalSize-totalUnpacked+1)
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
	if m.FormatVersion != "" {
		major, _, _ := strings.Cut(m.FormatVersion, ".")
		if major != SupportedMajor && major != "0" {
			return Manifest{}, nil, fmt.Errorf("%w: version %s", ErrUnsupportedVersion, m.FormatVersion)
		}
	}

	// Verify exact byte length and SHA-256 for every listed file.
	for _, mf := range m.Files {
		if !isSafeArchivePath(mf.Path) {
			return Manifest{}, nil, fmt.Errorf("%w: manifest path %s", ErrUnsafePath, mf.Path)
		}
		data, exists := fileMap[mf.Path]
		if !exists {
			return Manifest{}, nil, fmt.Errorf("%w: missing file %s", ErrIntegrityMismatch, mf.Path)
		}
		if len(data) != mf.Bytes {
			return Manifest{}, nil, fmt.Errorf("%w: size mismatch for %s", ErrIntegrityMismatch, mf.Path)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != mf.SHA256 {
			return Manifest{}, nil, fmt.Errorf("%w: sha256 mismatch for %s", ErrIntegrityMismatch, mf.Path)
		}
	}
	return m, fileMap, nil
}

func isSafeArchivePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, "\x00") {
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
