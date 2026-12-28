package localsource

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	maxGitBytes   int64 = 128 << 20
	maxGitEntries       = 16000
	maxCommits          = 40
)

var (
	looseObjectDir = regexp.MustCompile(`^[0-9a-f]{2}$`)
	looseObject    = regexp.MustCompile(`^[0-9a-f]{38}$`)
	packObject     = regexp.MustCompile(`^pack-[0-9a-f]{40}\.(pack|idx)$`)
	commitID       = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func readGit(ctx context.Context, root *os.File, since, untilExclusive time.Time, snapshot *Snapshot) error {
	git, err := exec.LookPath("git")
	if err != nil {
		return errors.New("读取 Git 来源需要本机已安装 Git")
	}
	metadata, err := openChild(root, ".git", true)
	if err != nil {
		return errors.New("请选择含独立 .git 目录的 Git 工作树根目录")
	}
	defer metadata.Close()

	// Git receives an isolated copy of selected metadata. Source configs, alternates,
	// worktree pointers, promisor files, hooks and symlinks are never copied.
	isolated, err := os.MkdirTemp("", "linyan-local-git-")
	if err != nil {
		return errors.New("无法为 Git 读取准备本机临时目录")
	}
	defer os.RemoveAll(isolated)
	if err := snapshotGit(ctx, metadata, isolated); err != nil {
		return err
	}
	args := []string{"--no-pager", "--no-replace-objects", "--git-dir=" + isolated, "log",
		"--no-notes", "--no-decorate", "--no-show-signature", "--no-color", "--format=%H%x00%s",
		fmt.Sprintf("--max-count=%d", maxCommits+1)}
	if !since.IsZero() {
		args = append(args, "--since="+since.Format(time.RFC3339))
	}
	if !untilExclusive.IsZero() {
		// Git's upper bound is inclusive and commit timestamps have second precision.
		args = append(args, "--until="+untilExclusive.Add(-time.Second).Format(time.RFC3339))
	}
	args = append(args, "HEAD", "--")
	cmd := exec.CommandContext(ctx, git, args...)
	cmd.Dir = isolated
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C"}
	if root := os.Getenv("SystemRoot"); root != "" {
		cmd.Env = append(cmd.Env, "SystemRoot="+root)
	}
	stdout := &limitedOutput{remaining: 128 << 10}
	cmd.Stdout = stdout
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Git HEAD 无可读的本机提交历史")
	}
	snapshot.Limited = stdout.truncated
	for _, line := range strings.Split(stdout.buffer.String(), "\n") {
		id, subject, ok := strings.Cut(line, "\x00")
		if !ok || !commitID.MatchString(id) {
			continue
		}
		if len(snapshot.Entries) == maxCommits {
			snapshot.Limited = true
			break
		}
		if summary := cleanText(subject, 280); summary != "" {
			snapshot.Entries = append(snapshot.Entries, Entry{Reference: snapshot.Reference + "@" + id, Text: summary})
		}
	}
	return nil
}

type limitedOutput struct {
	buffer    bytes.Buffer
	remaining int
	truncated bool
}

func (out *limitedOutput) Write(data []byte) (int, error) {
	count := len(data)
	if count > out.remaining {
		out.truncated = true
		data = data[:out.remaining]
	}
	out.buffer.Write(data)
	out.remaining -= len(data)
	return count, nil
}

type gitCopyBudget struct {
	ctx     context.Context
	bytes   int64
	entries int
}

func snapshotGit(ctx context.Context, gitDir *os.File, dest string) error {
	budget := gitCopyBudget{ctx: ctx, bytes: maxGitBytes, entries: maxGitEntries}
	if err := os.MkdirAll(filepath.Join(dest, "refs", "heads"), 0700); err != nil {
		return errors.New("无法准备 Git 引用目录")
	}
	if err := os.Mkdir(filepath.Join(dest, "objects"), 0700); err != nil {
		return errors.New("无法准备 Git 对象目录")
	}
	for _, name := range []string{"HEAD", "packed-refs", "shallow"} {
		err := budget.copyFile(gitDir, name, dest, 4<<20)
		if err != nil && (name == "HEAD" || !errors.Is(err, os.ErrNotExist)) {
			return fmt.Errorf("无法读取本机 Git %s", name)
		}
	}
	return budget.copyTree(gitDir, dest, "", 0)
}

func (b *gitCopyBudget) copyTree(src *os.File, dest, relative string, depth int) error {
	entries, limited, err := listEntries(src, &b.entries)
	if limited || depth > 12 {
		return errors.New("本机 Git 元数据超过读取范围")
	}
	if err != nil {
		return errors.New("无法列出本机 Git 元数据")
	}
	for _, entry := range entries {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		childRel := relative + "/" + name
		if entry.IsDir() && gitDirectory(relative, name) {
			child, err := openChild(src, name, true)
			if err != nil {
				return errors.New("无法安全读取本机 Git 元数据目录")
			}
			childDest := filepath.Join(dest, name)
			err = os.MkdirAll(childDest, 0700)
			if err == nil {
				err = b.copyTree(child, childDest, childRel, depth+1)
			}
			child.Close()
			if err != nil {
				return err
			}
		} else if entry.Type().IsRegular() && gitFile(relative, name) {
			limit := maxGitBytes
			if strings.HasPrefix(relative, "/refs/") {
				limit = 4096
			}
			if err := b.copyFile(src, name, dest, limit); err != nil {
				return fmt.Errorf("无法复制本机 Git 元数据：%w", err)
			}
		}
	}
	return nil
}

func gitDirectory(relative, name string) bool {
	switch relative {
	case "":
		return name == "refs" || name == "objects"
	case "/refs":
		return name == "heads" || name == "tags" || name == "remotes"
	case "/objects":
		return name == "pack" || looseObjectDir.MatchString(name)
	default:
		return strings.HasPrefix(relative, "/refs/") && safeRefName(name)
	}
}

func gitFile(relative, name string) bool {
	if strings.HasPrefix(relative, "/refs/") {
		return safeRefName(name)
	}
	if relative == "/objects/pack" {
		return packObject.MatchString(name)
	}
	return strings.HasPrefix(relative, "/objects/") && looseObject.MatchString(name)
}

func safeRefName(name string) bool {
	return !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, `/\:*?"<>|`) && !strings.HasSuffix(name, ".lock")
}

func (b *gitCopyBudget) copyFile(src *os.File, name, dest string, fileLimit int64) error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	file, err := openChild(src, name, false)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	limit := min(fileLimit, b.bytes)
	if info.Size() > limit {
		return errors.New("本机 Git 元数据超过 128 MiB 读取上限")
	}
	out, err := os.OpenFile(filepath.Join(dest, name), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	count, copyErr := io.Copy(out, io.LimitReader(file, limit+1))
	closeErr := out.Close()
	if count > limit {
		return errors.New("本机 Git 元数据超过读取上限")
	}
	b.bytes -= count
	return errors.Join(copyErr, closeErr)
}
