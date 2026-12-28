package localsource

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

func TestCollectGroupsPreservesSelectionOrderAndReferences(t *testing.T) {
	var selections []Selection
	for _, text := range []string{"first milestone", "second milestone", "third milestone"} {
		root := canonicalTemp(t)
		writeFixture(t, filepath.Join(root, "status.md"), text)
		selections = append(selections, Selection{Kind: "folder", Path: root})
	}
	ctx := context.Background()
	want, err := Collect(ctx, selections, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := CollectGroups(ctx, selections, [][]int{{3, 1}, {2}}, time.Time{}, time.Time{})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("grouped snapshots = %#v, %v, want %#v", got, err, want)
	}
}

func TestCollectGroupsRejectsInvalidPartition(t *testing.T) {
	root := canonicalTemp(t)
	selections := []Selection{
		{Kind: "folder", Path: filepath.Join(root, "first")},
		{Kind: "folder", Path: filepath.Join(root, "second")},
	}
	tests := []struct {
		name   string
		groups [][]int
	}{
		{name: "empty group", groups: [][]int{{}, {1, 2}}},
		{name: "unassigned", groups: [][]int{{1}}},
		{name: "overlap", groups: [][]int{{1, 2}, {1}}},
		{name: "zero index", groups: [][]int{{0, 1, 2}}},
		{name: "out of range", groups: [][]int{{1, 2, 3}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := CollectGroups(context.Background(), selections, test.groups, time.Time{}, time.Time{})
			if got != nil || err == nil || !strings.HasPrefix(err.Error(), "本地来源分组") {
				t.Fatalf("invalid partition returned %#v, %v", got, err)
			}
		})
	}
}

func TestCollectGroupsReturnsFirstErrorWithoutPartialSnapshots(t *testing.T) {
	root := canonicalTemp(t)
	selections := []Selection{
		{Kind: "folder", Path: filepath.Join(root, "missing-first")},
		{Kind: "folder", Path: root},
		{Kind: "folder", Path: filepath.Join(root, "missing-third")},
	}
	groups := [][]int{{3, 1}, {2}}
	got, err := CollectGroups(context.Background(), selections, groups, time.Time{}, time.Time{})
	if got != nil || err == nil || !strings.HasPrefix(err.Error(), "本地来源 3：") {
		t.Fatalf("grouped reads returned %#v, %v", got, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err = CollectGroups(ctx, selections, groups, time.Time{}, time.Time{})
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled reads returned %#v, %v", got, err)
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
