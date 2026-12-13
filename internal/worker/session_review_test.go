package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func reviewTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required for the workspace diff fixture")
	}
	cmd := exec.Command(git, append([]string{"-c", "user.name=AgentTether Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func writeReviewFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceDiffScopeAndBase(t *testing.T) {
	dir := t.TempDir()
	reviewTestGit(t, dir, "init")
	const file = "scope/review target.ts"
	writeReviewFixture(t, dir, file, "initial\n")
	writeReviewFixture(t, dir, "other.txt", "outside\n")
	reviewTestGit(t, dir, "add", ".")
	reviewTestGit(t, dir, "commit", "-m", "fixture before task")
	base := reviewTestGit(t, dir, "rev-parse", "HEAD")
	writeReviewFixture(t, dir, file, "committed\n")
	reviewTestGit(t, dir, "commit", "-am", "fixture during task")
	writeReviewFixture(t, dir, file, "staged\n")
	reviewTestGit(t, dir, "add", file)
	writeReviewFixture(t, dir, file, "staged\nunstaged\n")
	writeReviewFixture(t, dir, "scope/new.txt", "untracked content")
	writeReviewFixture(t, dir, "other.txt", "outside edit\n")
	before := reviewTestGit(t, dir, "status", "--porcelain")

	workspace := filepath.Join(dir, "scope")
	diff := readWorkspaceDiff(context.Background(), workspace, base)
	if diff.Error != "" || diff.Base != base || !diff.TaskBase || !strings.Contains(diff.Patch, "-initial\n+staged\n+unstaged\n") {
		t.Fatalf("expected staged, unstaged and committed changes since the task started: %+v", diff)
	}
	if !slices.Equal(diff.Untracked, []string{"scope/new.txt"}) || strings.Contains(diff.Patch, "other.txt") || strings.Contains(diff.Patch, "untracked content") {
		t.Fatalf("unexpected files or untracked content in the review: %+v", diff)
	}
	current := readWorkspaceDiff(context.Background(), workspace, "")
	if current.Error != "" || current.TaskBase || !strings.Contains(current.Patch, "-committed\n+staged\n+unstaged\n") {
		t.Fatalf("expected a diff against current HEAD: %+v", current)
	}
	if after := reviewTestGit(t, dir, "status", "--porcelain"); before != after {
		t.Fatalf("reading the diff touched the workspace: %q -> %q", before, after)
	}
}

func TestWorkspaceDiffWithoutCommits(t *testing.T) {
	dir := t.TempDir()
	reviewTestGit(t, dir, "init")
	writeReviewFixture(t, dir, "first.txt", "first staged line\n")
	reviewTestGit(t, dir, "add", "first.txt")
	diff := readWorkspaceDiff(context.Background(), dir, "")
	if diff.Error != "" || diff.Base != "" || !strings.Contains(diff.Patch, "+first staged line") {
		t.Fatalf("expected the first staged file before the first commit: %+v", diff)
	}
}
