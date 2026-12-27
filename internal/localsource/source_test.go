package localsource

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFolderReadsBoundedEvidenceAndSkipsLinks(t *testing.T) {
	root := canonicalTemp(t)
	outside := canonicalTemp(t)
	writeFixture(t, filepath.Join(root, "status.md"), "real milestone\n"+strings.Repeat("月", maxExcerpt))
	writeFixture(t, filepath.Join(root, ".credentials.txt"), "hidden fixture")
	writeFixture(t, filepath.Join(outside, "private.txt"), "outside fixture")
	linkErr := os.Symlink(filepath.Join(outside, "private.txt"), filepath.Join(root, "escape.txt"))
	if linkErr == nil {
		if err := os.Symlink(outside, filepath.Join(root, "escape-dir")); err != nil {
			t.Fatal(err)
		}
	}
	snapshots, err := Collect(context.Background(), []Selection{{Kind: "folder", Path: root}}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	s := snapshots[0]
	if !s.Limited || len(s.Entries) != 1 || !strings.Contains(s.Entries[0].Text, "real milestone") || len(s.Entries[0].Text) > maxExcerpt {
		t.Fatalf("unexpected folder snapshot: %#v", s)
	}
	if linkErr == nil {
		_, err := Collect(context.Background(), []Selection{{Kind: "folder", Path: filepath.Join(root, "escape-dir")}}, time.Time{})
		if err == nil {
			t.Fatal("selected symlink unexpectedly accepted")
		}
	}
}

func TestGitUsesActualPackedHistoryAndSelectedRoot(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git required for real checkout fixture")
	}
	root := filepath.Join(canonicalTemp(t), "work ; checkout")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, git, root, "init", "--quiet", "--object-format=sha1")
	gitFixture(t, git, root, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "真实交付记录")
	gitFixture(t, git, root, "gc", "--quiet")
	// These references are outside the selected root and must never affect a read.
	writeFixture(t, filepath.Join(root, ".git", "objects", "info", "alternates"), canonicalTemp(t)+"\n")
	gitFixture(t, git, root, "config", "include.path", filepath.Join(canonicalTemp(t), "missing-config"))
	selection := []Selection{{Kind: "git", Path: root}}
	snapshots, err := Collect(context.Background(), selection, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	entries := snapshots[0].Entries
	if len(entries) != 1 || entries[0].Text != "真实交付记录" || !strings.Contains(entries[0].Reference, "@") {
		t.Fatalf("unexpected Git evidence: %#v", entries)
	}
	snapshots, err = Collect(context.Background(), selection, time.Now().Add(time.Hour))
	if err != nil || len(snapshots[0].Entries) != 0 {
		t.Fatalf("time bound failed: %#v, %v", snapshots, err)
	}
	shared := filepath.Join(canonicalTemp(t), "alternate objects")
	gitFixture(t, git, canonicalTemp(t), "clone", "--quiet", "--shared", root, shared)
	if _, err := Collect(context.Background(), []Selection{{Kind: "git", Path: shared}}, time.Time{}); err == nil {
		t.Fatal("Git collection unexpectedly resolved an object through external alternates")
	}
	descendant := filepath.Join(root, "child")
	if err := os.Mkdir(descendant, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Collect(context.Background(), []Selection{{Kind: "git", Path: descendant}}, time.Time{}); err == nil {
		t.Fatal("Git collection must not discover an ancestor repository")
	}
	moved := filepath.Join(canonicalTemp(t), "metadata")
	if err := os.Rename(filepath.Join(root, ".git"), moved); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, ".git"), "gitdir: "+moved+"\n")
	if _, err := Collect(context.Background(), selection, time.Time{}); err == nil {
		t.Fatal("Git collection must not follow an external gitdir file")
	}
}

func canonicalTemp(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func writeFixture(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func gitFixture(t *testing.T, git, root string, args ...string) {
	t.Helper()
	cmd := exec.Command(git, args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}
