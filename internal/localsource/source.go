// Package localsource reads bounded evidence from directories selected for a local task.
package localsource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxSources      = 4
	maxDepth        = 5
	maxEntries      = 4096
	maxFiles        = 16
	maxExcerpt      = 1000
	maxEvidenceFile = 16 << 10
)

// Selection is an explicit task input. Paths are never inferred from prompts.
type Selection struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type Entry struct {
	Reference string
	Text      string
}

type Snapshot struct {
	Kind      string
	Reference string
	Entries   []Entry
	Limited   bool
}

func Validate(selections []Selection) error {
	if len(selections) > maxSources {
		return fmt.Errorf("每项任务最多选择 %d 个本地来源", maxSources)
	}
	seen := make(map[Selection]bool)
	for _, sel := range selections {
		if sel.Kind != "git" && sel.Kind != "folder" {
			return errors.New("本地来源类型必须为 git 或 folder")
		}
		if !filepath.IsAbs(sel.Path) || filepath.Clean(sel.Path) != sel.Path || strings.IndexByte(sel.Path, 0) >= 0 || len(sel.Path) > 4096 {
			return errors.New("请选择规范的本地绝对目录路径")
		}
		if seen[sel] {
			return errors.New("同一任务只能添加该本地来源一次")
		}
		seen[sel] = true
	}
	return nil
}

// CheckDirectories verifies that each selected root can be opened without following links.
func CheckDirectories(selections []Selection) error {
	if err := Validate(selections); err != nil {
		return err
	}
	for i, sel := range selections {
		root, err := openSelectedDirectory(sel.Path)
		if err != nil {
			return fmt.Errorf("本地来源 %d：无法打开所选目录，请检查访问权限与符号链接", i+1)
		}
		if sel.Kind == "git" {
			metadata, err := openChild(root, ".git", true)
			root.Close()
			if err != nil {
				return fmt.Errorf("本地来源 %d：请选择含独立 .git 目录的 Git 工作树根目录", i+1)
			}
			metadata.Close()
		} else {
			root.Close()
		}
	}
	return nil
}

// Collect reads each selection sequentially under a single deadline and returns relative references.
func Collect(ctx context.Context, selections []Selection, since time.Time) ([]Snapshot, error) {
	return CollectWindow(ctx, selections, since, time.Time{})
}

// CollectWindow reads selections sequentially with an optional exclusive Git end time.
func CollectWindow(ctx context.Context, selections []Selection, since, untilExclusive time.Time) ([]Snapshot, error) {
	if err := Validate(selections); err != nil {
		return nil, err
	}
	group := make([]int, len(selections))
	for i := range group {
		group[i] = i + 1
	}
	return collectGroups(ctx, selections, [][]int{group}, since, untilExclusive)
}

// CollectGroups reads groups concurrently under one deadline. Each group contains
// 1-based selection indexes in read order and must be part of a complete,
// disjoint partition. Snapshots are returned in selection order. A zero
// untilExclusive time leaves the Git end time unbounded.
func CollectGroups(ctx context.Context, selections []Selection, groups [][]int, since, untilExclusive time.Time) ([]Snapshot, error) {
	if err := Validate(selections); err != nil {
		return nil, err
	}
	var seen [maxSources]bool
	count := 0
	for _, group := range groups {
		if len(group) == 0 {
			return nil, errors.New("本地来源分组不能为空")
		}
		for _, index := range group {
			if index < 1 || index > len(selections) || seen[index-1] {
				return nil, errors.New("本地来源分组必须使用有效且不重复的来源编号")
			}
			seen[index-1] = true
			count++
		}
	}
	if count != len(selections) {
		return nil, errors.New("本地来源分组必须覆盖所有来源")
	}
	return collectGroups(ctx, selections, groups, since, untilExclusive)
}

func collectGroups(ctx context.Context, selections []Selection, groups [][]int, since, untilExclusive time.Time) ([]Snapshot, error) {
	if len(selections) == 0 {
		return nil, nil
	}

	deadline, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	defer cancel(nil)

	snapshots := make([]Snapshot, len(selections))
	var workers sync.WaitGroup
	for _, group := range groups {
		workers.Go(func() {
			for _, index := range group {
				if ctx.Err() != nil {
					return
				}
				snapshot, err := collect(ctx, selections[index-1], since, untilExclusive, index)
				if err != nil {
					cancel(fmt.Errorf("本地来源 %d：%w", index, err))
					return
				}
				snapshots[index-1] = snapshot
			}
		})
	}
	workers.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return snapshots, nil
}

func collect(ctx context.Context, sel Selection, since, untilExclusive time.Time, index int) (Snapshot, error) {
	var snapshot Snapshot
	root, err := openSelectedDirectory(sel.Path)
	if err != nil {
		return snapshot, errors.New("无法打开所选目录，请检查访问权限与符号链接")
	}
	defer root.Close()
	snapshot.Kind = sel.Kind
	snapshot.Reference = fmt.Sprintf("local-%s-%d:%s", sel.Kind, index, cleanText(filepath.Base(sel.Path), 128))
	if sel.Kind == "git" {
		err = readGit(ctx, root, since, untilExclusive, &snapshot)
	} else {
		remaining := maxEntries
		err = readFolder(ctx, root, "", 0, &remaining, &snapshot)
	}
	return snapshot, err
}

func openSelectedDirectory(path string) (*os.File, error) {
	volume := filepath.VolumeName(path)
	root, err := openVolume(volume)
	if err != nil {
		return nil, err
	}
	relative := strings.TrimPrefix(path[len(volume):], string(filepath.Separator))
	if relative == "" {
		root.Close()
		return nil, errors.New("请选择具体目录")
	}
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		next, err := openChild(root, part, true)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

func listEntries(dir *os.File, remaining *int) ([]os.DirEntry, bool, error) {
	entries, err := dir.ReadDir(*remaining + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	limited := len(entries) > *remaining
	if limited {
		entries = entries[:*remaining]
	}
	*remaining -= len(entries)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, limited, nil
}

func readFolder(ctx context.Context, dir *os.File, relative string, depth int, remaining *int, snapshot *Snapshot) error {
	entries, limited, err := listEntries(dir, remaining)
	if err != nil {
		return errors.New("无法列出所选文件夹")
	}
	snapshot.Limited = snapshot.Limited || limited
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(snapshot.Entries) >= maxFiles {
			snapshot.Limited = true
			break
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		rel := filepath.Join(relative, name)
		if entry.IsDir() {
			if depth >= maxDepth || *remaining == 0 {
				snapshot.Limited = true
				continue
			}
			child, err := openChild(dir, name, true)
			if err != nil {
				continue
			}
			err = readFolder(ctx, child, rel, depth+1, remaining, snapshot)
			child.Close()
			if err != nil {
				return err
			}
			continue
		}
		if !entry.Type().IsRegular() || !isTextFile(name) {
			continue
		}
		file, err := openChild(dir, name, false)
		if err != nil {
			continue
		}
		structured := IsWeeklyEvidenceFile(name)
		limit := maxExcerpt
		if structured {
			limit = maxEvidenceFile
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(limit+1)))
		file.Close()
		if err != nil || strings.IndexByte(string(data), 0) >= 0 {
			continue
		}
		if len(data) > limit {
			snapshot.Limited = true
			if structured {
				continue
			}
			data = data[:maxExcerpt]
			for len(data) > 0 && !utf8.Valid(data) && !utf8.RuneStart(data[len(data)-1]) {
				data = data[:len(data)-1]
			}
			if len(data) > 0 && !utf8.Valid(data) {
				data = data[:len(data)-1]
			}
		}
		text := strings.TrimSpace(string(data))
		if !structured {
			text = cleanText(text, maxExcerpt)
		}
		if utf8.Valid(data) && text != "" {
			ref := snapshot.Reference + "/" + cleanText(filepath.ToSlash(rel), 512)
			snapshot.Entries = append(snapshot.Entries, Entry{Reference: ref, Text: text})
		}
	}
	return nil
}

func isTextFile(name string) bool {
	if IsWeeklyEvidenceFile(name) {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".txt", ".csv", ".tsv", ".rst", ".log":
		return true
	default:
		return false
	}
}

const (
	WeeklyChangeSuffix  = ".linyan-change.json"
	WeeklyReleaseSuffix = ".linyan-release.json"
)

// IsWeeklyEvidenceFile identifies structured change and release records.
func IsWeeklyEvidenceFile(name string) bool {
	return strings.HasSuffix(name, WeeklyChangeSuffix) || strings.HasSuffix(name, WeeklyReleaseSuffix)
}

func cleanText(text string, limit int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
