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
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
	"github.com/Cnkore007/Linyan/internal/weekly"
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
	ErrSnapshotChanged    = errors.New("legacy: archive does not match the previewed snapshot")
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
	Format                  string                   `json:"format"`
	FormatVersion           string                   `json:"format_version"`
	SnapshotID              string                   `json:"snapshot_id"`
	CreatedAt               string                   `json:"created_at"`
	Scope                   []string                 `json:"scope"`
	Encrypted               bool                     `json:"encrypted"`
	SourcePlatform          string                   `json:"source_platform"`
	TargetPlatforms         []string                 `json:"target_platforms"`
	DefaultState            string                   `json:"default_state"`
	Files                   []ManifestFile           `json:"files"`
	Attachments             []store.LegacyAttachment `json:"attachments,omitempty"`
	ExcludedAttachmentCount int                      `json:"excluded_attachment_count,omitempty"`
	ModelInventory          []ModelInventoryEntry    `json:"model_inventory,omitempty"`
}

// ExportOptions controls what gets packaged into a .linyan archive.
type ExportOptions struct {
	OutputPath         string
	Passphrase         string
	Scopes             []string // empty means all scopes
	ExcludeAttachments bool
	SnapshotID         string
	noReplace          bool
	modelInventory     []ModelInventoryEntry
}

// ExportResult summarizes the generated snapshot.
type ExportResult struct {
	OutputPath              string                `json:"output_path"`
	Files                   []ManifestFile        `json:"files,omitempty"`
	SnapshotID              string                `json:"snapshot_id"`
	Encrypted               bool                  `json:"encrypted"`
	Bytes                   int64                 `json:"bytes"`
	FileCount               int                   `json:"file_count"`
	Warnings                []string              `json:"warnings,omitempty"`
	ExcludedAttachmentCount int                   `json:"excluded_attachment_count,omitempty"`
	ModelInventory          []ModelInventoryEntry `json:"model_inventory,omitempty"`
}

// InspectReport gives an offline preview before restoring.
type InspectReport struct {
	Format                  string                `json:"format"`
	FormatVersion           string                `json:"format_version"`
	SnapshotID              string                `json:"snapshot_id"`
	CreatedAt               string                `json:"created_at"`
	SourcePlatform          string                `json:"source_platform"`
	Encrypted               bool                  `json:"encrypted"`
	AlreadyImported         bool                  `json:"already_imported"`
	NodeCount               int                   `json:"node_count"`
	EdgeCount               int                   `json:"edge_count"`
	TombstoneCount          int                   `json:"tombstone_count"`
	SkillCount              int                   `json:"skill_count"`
	SkillVersionCount       int                   `json:"skill_version_count"`
	FeedbackCount           int                   `json:"feedback_count"`
	SkillConflicts          []SkillConflict       `json:"skill_conflicts,omitempty"`
	TaskCount               int                   `json:"task_count"`
	ReceiptCount            int                   `json:"receipt_count"`
	AttachmentCount         int                   `json:"attachment_count"`
	AttachmentBytes         int64                 `json:"attachment_bytes"`
	ExcludedAttachmentCount int                   `json:"excluded_attachment_count,omitempty"`
	ModelInventory          []ModelInventoryEntry `json:"model_inventory,omitempty"`
	Files                   []ManifestFile        `json:"files,omitempty"`
	PayloadBytes            int64                 `json:"payload_bytes"`
	ArtifactCount           int                   `json:"artifact_count"`
	EvolutionReplayCount    int                   `json:"evolution_replay_count"`
	ArtifactVersionCount    int                   `json:"artifact_version_count"`
	EvalCaseCount           int                   `json:"eval_case_count"`
	PolicyHistoryCount      int                   `json:"policy_history_count"`
	ReauthItems             []string              `json:"reauth_items"`
	Conflicts               []string              `json:"conflicts,omitempty"`
	Warnings                []string              `json:"warnings,omitempty"`
}

// RestoreOptions carries the archive passphrase. Legacy flags remain accepted
// for callers of earlier releases. Restore always preserves conflicts and deletions.
type RestoreOptions struct {
	Passphrase              string
	ExpectedSnapshotID      string
	AllowResurrectForgotten bool
	PreserveConflicts       bool
}

// RestoreResult reports exact restore counts.
type RestoreResult struct {
	SnapshotID               string   `json:"snapshot_id"`
	SkippedReplay            bool     `json:"skipped_duplicate_snapshot"`
	RestoredNodes            int      `json:"restored_nodes"`
	SkippedTomb              int      `json:"skipped_tombstoned"`
	RestoredEdges            int      `json:"restored_edges"`
	RestoredTasks            int      `json:"restored_tasks"`
	RestoredSkillVersions    int      `json:"restored_skill_versions"`
	RestoredEvolutionReplays int      `json:"restored_evolution_replays"`
	RestoredFeedback         int      `json:"restored_feedback"`
	RestoredSkills           int      `json:"restored_skills"`
	RestoredAttachments      int      `json:"restored_attachments"`
	RestoredArts             int      `json:"restored_artifacts"`
	RestoredEvals            int      `json:"restored_eval_cases"`
	PausedItems              int      `json:"paused_items"`
	PendingActions           int      `json:"pending_actions"` // Always 0 after safe restore!
	ConflictsKept            []string `json:"conflicts_kept,omitempty"`
	Warnings                 []string `json:"warnings,omitempty"`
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
	if len(opts.Scopes) == 0 || slices.Contains(opts.Scopes, string(core.ScopePersonal)) {
		opts.modelInventory = readModelInventory(ctx, st.Path())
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
		OutputPath:              opts.OutputPath,
		Files:                   manifest.Files,
		SnapshotID:              manifest.SnapshotID,
		Encrypted:               manifest.Encrypted,
		Bytes:                   written,
		FileCount:               len(manifest.Files) + 1,
		Warnings:                warnings,
		ExcludedAttachmentCount: manifest.ExcludedAttachmentCount,
		ModelInventory:          manifest.ModelInventory,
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

var portableCustomerID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// Portable tasks carry their identity and constraints. Source selections and
// execution state are device-local.
func portableTask(t core.Task) core.Task {
	customer := weekly.CustomerID(t)
	period := portableTaskPeriod(t)
	t.Status = core.TaskStatusPaused
	t.ActiveRunID = ""
	t.Metadata = nil
	if t.Kind == core.TaskKindWeeklyReport && portableCustomerID.MatchString(customer) {
		t.Metadata = map[string]any{"customer_id": customer}
	}
	if period != nil {
		weekly.SetTaskPeriod(&t, period)
	}
	return t
}

func portableTaskPeriod(task core.Task) *weekly.Period {
	if task.Kind != core.TaskKindWeeklyReport {
		return nil
	}
	period := weekly.TaskPeriod(task)
	if period == nil {
		return nil
	}
	if _, err := weekly.FreezePeriod(*period); err != nil {
		return nil
	}
	// A database may move to a host with newer time-zone data. Keep the exact
	// instants fixed by the original task revision.
	period.StartAt = period.StartAt.UTC()
	period.EndAt = period.EndAt.UTC()
	return period
}

func portableAction(a core.Action) core.Action {
	a.Replayable = false
	a.AccountRef = ""
	switch a.State {
	case core.ActionSubmitted:
		a.State = core.ActionUnknown
	case core.ActionPlanned, core.ActionReserved:
		a.State = core.ActionInvalidated
	}
	return a
}

func portablePolicy(p core.Policy) core.Policy {
	p.AllowUpload = false
	p.AllowPaidCall = false
	p.AllowDownload = false
	return p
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

	readme := "# 灵衍 · 离线备份\n\n系统不会导出已保存的凭据。个人内容及手动添加的附件可能包含敏感信息。\n恢复后所有任务与定时规则默认暂停，已提交外部操作绝不会自动重放。\n"
	files = append(files, archiveFile{path: "README.md", data: []byte(readme)})

	persona, err := st.GetDefaultPersona(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if persona != nil && keepScope(string(core.ScopePersonal)) {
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
			p.ResolveOnRestore = false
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
			keptPols = append(keptPols, portablePolicy(p))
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
	var keptTombs []core.MemoryTombstone
	for _, tomb := range tombs {
		if keepScope(tomb.Scope) {
			keptTombs = append(keptTombs, tomb)
			usedScopes[tomb.Scope] = true
		}
	}
	if err := addJSON("memory/tombstones.json", keptTombs); err != nil {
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
			keptTasks = append(keptTasks, portableTask(t))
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
			keptActions = append(keptActions, portableAction(a))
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
	keptArtifactIDs := make(map[string]bool)
	for _, a := range allArts {
		if keepScope(a.Scope) {
			keptArts = append(keptArts, a)
			keptArtifactIDs[a.ID] = true
			warnings = append(warnings, scanSensitive("artifact:"+a.ID, a.Content)...)
		}
	}
	if err := addJSON("artifacts/index.json", keptArts); err != nil {
		return Manifest{}, nil, nil, err
	}
	comparisonReviews, err := exportComparisonReviews(ctx, st, keptArts, keptTasks)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if len(comparisonReviews) > 0 {
		if err := addJSON("weekly/comparison_reviews.json", comparisonReviews); err != nil {
			return Manifest{}, nil, nil, err
		}
	}

	history, err := readArtifactHistory(ctx, st, keptArtifactIDs)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if len(history) != 0 {
		if err := addJSON("artifacts/history.json", history); err != nil {
			return Manifest{}, nil, nil, err
		}
	}

	// Export portable SKILL.md metadata/bodies with scripts strictly disabled.
	reg := skills.NewRegistry(st, nil)
	allSkills, err := reg.ListAll(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptSkills []skills.Skill
	var keptVersions []skills.Revision
	for _, sk := range allSkills {
		versions, err := reg.ListVersions(ctx, sk.ID)
		if err != nil {
			return Manifest{}, nil, nil, err
		}
		included := make(map[string]string)
		for _, revision := range versions.Versions {
			if keepScope(revision.Skill.Scope) {
				included[revision.Digest] = revision.Skill.Scope
			}
		}
		for _, revision := range versions.Versions {
			if _, keep := included[revision.Digest]; !keep {
				continue
			}
			if included[revision.ParentDigest] != revision.Skill.Scope {
				revision.ParentDigest = ""
			}
			keptVersions = append(keptVersions, revision)
		}
		if !keepScope(sk.Scope) {
			continue
		}
		sk.SourcePath = ""
		sk.ScriptsDisabled = true
		keptSkills = append(keptSkills, sk)
		md := fmt.Sprintf("---\nname: %s\nversion: %s\ndescription: %s\nscope: %s\noffline_capable: %t\n---\n\n%s\n",
			sk.Name, sk.Version, sk.Description, sk.Scope, sk.OfflineCapable, sk.Body)
		files = append(files, archiveFile{path: fmt.Sprintf("skills/%s/SKILL.md", sk.ID), data: []byte(md)})
	}
	if err := addJSON("skills/index.json", keptSkills); err != nil {
		return Manifest{}, nil, nil, err
	}

	if err := addJSON("skills/history.json", keptVersions); err != nil {
		return Manifest{}, nil, nil, err
	}
	routingFeedback, err := learning.ExportRoutingFeedback(ctx, st, keepScope)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if err := addJSON("learning/routing_feedback.json", routingFeedback); err != nil {
		return Manifest{}, nil, nil, err
	}
	executionHistory, err := learning.ExportExecutionHistory(ctx, st, keepScope)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if err := addJSON("learning/execution_history.json", executionHistory); err != nil {
		return Manifest{}, nil, nil, err
	}

	replays, err := exportEvolutionReplays(ctx, st, keptTasks, keepScope)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	if len(replays) != 0 {
		if err := addJSON("learning/evolution_replays.json", replays); err != nil {
			return Manifest{}, nil, nil, err
		}
	}

	// Export portable regression eval cases (evaluation/cases.json).
	evalCases, err := st.ListEvalCases(ctx)
	if err != nil {
		return Manifest{}, nil, nil, err
	}
	var keptEvals []store.EvalCaseRecord
	for _, c := range evalCases {
		if keepScope(c.Scope) {
			keptEvals = append(keptEvals, c)
		}
	}
	if err := addJSON("evaluation/cases.json", keptEvals); err != nil {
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
		ModelInventory:  opts.modelInventory,
	}
	// Explicit project filters never include global personal attachments.
	if keepScope(string(core.ScopePersonal)) {
		attachments, err := st.ListLegacyAttachments(ctx)
		if err != nil {
			return Manifest{}, nil, nil, err
		}
		if !opts.ExcludeAttachments && len(attachments) > 0 && !usedScopes[string(core.ScopePersonal)] {
			manifest.Scope = append(manifest.Scope, string(core.ScopePersonal))
			sort.Strings(manifest.Scope)
		}
		if opts.ExcludeAttachments {
			manifest.ExcludedAttachmentCount = len(attachments)
		} else {
			manifest.Attachments = attachments
			for _, a := range attachments {
				manifest.Files = append(manifest.Files, ManifestFile{Path: attachmentPrefix + a.ID, Bytes: a.Bytes, SHA256: a.SHA256})
			}
		}
	}

	if _, _, err := streamManifestEntries(manifest); err != nil {
		return Manifest{}, nil, nil, err
	}
	return manifest, files, warnings, nil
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
