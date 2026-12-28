package localsource

import (
	"context"
	"os/exec"
	"slices"
	"testing"
	"time"
)

func TestGitPeriodIncludesStartAndExcludesEnd(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git required for real checkout fixture")
	}
	root := canonicalTemp(t)
	gitFixture(t, git, root, "init", "--quiet", "--object-format=sha1")
	start := time.Date(2024, 3, 10, 5, 0, 0, 0, time.UTC)
	end := start.Add(23 * time.Hour)
	for _, item := range []struct {
		at      time.Time
		subject string
	}{
		{start.Add(-time.Second), "before-start"},
		{start, "at-start"},
		{end.Add(-time.Second), "final-second"},
		{end, "at-end"},
	} {
		t.Setenv("GIT_AUTHOR_DATE", item.at.Format(time.RFC3339))
		t.Setenv("GIT_COMMITTER_DATE", item.at.Format(time.RFC3339))
		gitFixture(t, git, root, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", item.subject)
	}
	snapshots, err := CollectWindow(context.Background(), []Selection{{Kind: "git", Path: root}}, start, end)
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, entry := range snapshots[0].Entries {
		subjects = append(subjects, entry.Text)
	}
	if !slices.Equal(subjects, []string{"final-second", "at-start"}) {
		t.Fatalf("unexpected Git evidence: %v", subjects)
	}
}
