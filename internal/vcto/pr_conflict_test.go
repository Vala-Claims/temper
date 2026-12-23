package vcto

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// conflictFixture builds a repository with a bare origin remote whose feature
// branch and main branch both modify the same line, so merging the live main
// into a worktree at the feature head produces a real conflict. surfaceConflict
// fetches origin/main, so the fixture must push main to the remote. It returns
// the detached worktree path.
func conflictFixture(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("relies on POSIX shell semantics for git fixture")
	}
	tmp := t.TempDir()
	remote := filepath.Join(tmp, "remote.git")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir,
			"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A bare origin so surfaceConflict's `git fetch origin main` has a live tip
	// to fetch. A repo-local identity covers the worktree merge, which carries
	// no -c flags, even on a runner with no global git config.
	git(tmp, "init", "--bare", remote)
	git(repo, "init", "-b", "main")
	git(repo, "config", "user.name", "Fixture")
	git(repo, "config", "user.email", "fixture@example.test")
	git(repo, "remote", "add", "origin", remote)
	write("file.txt", "line1 original\n")
	git(repo, "add", "file.txt")
	git(repo, "commit", "-m", "base")
	git(repo, "checkout", "-b", "feature")
	write("file.txt", "line1 feature\n")
	git(repo, "add", "file.txt")
	git(repo, "commit", "-m", "feature")
	feature := git(repo, "rev-parse", "HEAD")
	git(repo, "checkout", "main")
	write("file.txt", "line1 main\n")
	git(repo, "add", "file.txt")
	git(repo, "commit", "-m", "main change")
	git(repo, "push", "-u", "origin", "main")
	git(repo, "push", "origin", "feature")

	worktree := filepath.Join(tmp, "wt")
	git(repo, "worktree", "add", "--detach", worktree, feature)
	return worktree
}

func TestSurfaceConflictSurfacesRealConflict(t *testing.T) {
	worktree := conflictFixture(t)
	ctx := context.Background()
	if err := surfaceConflict(ctx, worktree, "main"); err != nil {
		t.Fatalf("surfaceConflict: %v", err)
	}
	if !conflictMergeInProgress(ctx, worktree) {
		t.Fatal("expected MERGE_HEAD after a conflicting merge")
	}
	content, err := os.ReadFile(filepath.Join(worktree, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), conflictMarkerOpen) {
		t.Fatalf("expected conflict markers in file.txt, got:\n%s", content)
	}
	unresolved, err := conflictUnresolvedFiles(ctx, worktree)
	if err != nil {
		t.Fatal(err)
	}
	if len(unresolved) != 1 || unresolved[0] != "file.txt" {
		t.Fatalf("expected [file.txt] unresolved, got %v", unresolved)
	}
}

func TestSurfaceConflictCleanMergeIsNotAnError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on POSIX shell semantics for git fixture")
	}
	tmp := t.TempDir()
	remote := filepath.Join(tmp, "remote.git")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir,
			"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(tmp, "init", "--bare", remote)
	git(repo, "init", "-b", "main")
	git(repo, "config", "user.name", "Fixture")
	git(repo, "config", "user.email", "fixture@example.test")
	git(repo, "remote", "add", "origin", remote)
	write("a.txt", "a\n")
	git(repo, "add", "a.txt")
	git(repo, "commit", "-m", "base")
	git(repo, "checkout", "-b", "feature")
	write("b.txt", "b\n")
	git(repo, "add", "b.txt")
	git(repo, "commit", "-m", "feature adds b")
	feature := git(repo, "rev-parse", "HEAD")
	git(repo, "checkout", "main")
	write("a.txt", "a changed\n")
	git(repo, "add", "a.txt")
	git(repo, "commit", "-m", "main changes a")
	git(repo, "push", "-u", "origin", "main")
	git(repo, "push", "origin", "feature")

	worktree := filepath.Join(tmp, "wt")
	git(repo, "worktree", "add", "--detach", worktree, feature)

	ctx := context.Background()
	if err := surfaceConflict(ctx, worktree, "main"); err != nil {
		t.Fatalf("surfaceConflict on a clean merge must not error: %v", err)
	}
	unresolved, err := conflictUnresolvedFiles(ctx, worktree)
	if err != nil {
		t.Fatal(err)
	}
	if len(unresolved) != 0 {
		t.Fatalf("expected no unresolved files after a clean merge, got %v", unresolved)
	}
}

func TestConflictUnresolvedFilesAfterWorkerResolves(t *testing.T) {
	worktree := conflictFixture(t)
	ctx := context.Background()
	if err := surfaceConflict(ctx, worktree, "main"); err != nil {
		t.Fatal(err)
	}
	// The worker resolves the conflict by editing the file, removing the
	// markers, without staging. The index still carries conflict stages, but the
	// content is clean, so the resolution counts as complete.
	if err := os.WriteFile(filepath.Join(worktree, "file.txt"), []byte("line1 resolved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unresolved, err := conflictUnresolvedFiles(ctx, worktree)
	if err != nil {
		t.Fatal(err)
	}
	if len(unresolved) != 0 {
		t.Fatalf("expected no unresolved files after resolution, got %v", unresolved)
	}
}

func TestSurfaceConflictRejectsUnfetchableBase(t *testing.T) {
	worktree := conflictFixture(t)
	ctx := context.Background()
	if err := surfaceConflict(ctx, worktree, ""); err == nil {
		t.Fatal("expected an error for an empty base branch")
	}
	if err := surfaceConflict(ctx, worktree, "no-such-branch"); err == nil {
		t.Fatal("expected an error for a base branch that cannot be fetched")
	}
}

func TestFileHasConflictMarkers(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{"full conflict", "<<<<<<< HEAD\nx\n=======\ny\n>>>>>>> main\n", true},
		{"close marker only", "x\n>>>>>>> main\n", true},
		{"clean content", "line1 resolved\n", false},
		{"marker not at line start", "x <<<<<<< HEAD\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_"))
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := fileHasConflictMarkers(path); got != tc.want {
				t.Fatalf("fileHasConflictMarkers(%q) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
	if fileHasConflictMarkers(filepath.Join(dir, "missing")) {
		t.Fatal("a missing file must not report markers")
	}
}
