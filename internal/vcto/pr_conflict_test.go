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

// conflictFixture builds a repository whose feature branch and main branch both
// modify the same line, so merging main into a worktree at the feature head
// produces a real conflict. It returns the detached worktree path and the main
// head OID.
func conflictFixture(t *testing.T) (worktree, mainHead string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("relies on POSIX shell semantics for git fixture")
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo,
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
	git("init", "-b", "main")
	// A repo-local identity so every git command in this repository — including
	// the worktree merge surfaceConflict runs, which carries no -c flags — has a
	// committer identity even on a runner with no global git config.
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	write("file.txt", "line1 original\n")
	git("add", "file.txt")
	git("commit", "-m", "base")
	git("checkout", "-b", "feature")
	write("file.txt", "line1 feature\n")
	git("add", "file.txt")
	git("commit", "-m", "feature")
	feature := git("rev-parse", "HEAD")
	git("checkout", "main")
	write("file.txt", "line1 main\n")
	git("add", "file.txt")
	git("commit", "-m", "main change")
	mainHead = git("rev-parse", "HEAD")

	worktree = filepath.Join(t.TempDir(), "wt")
	git("worktree", "add", "--detach", worktree, feature)
	return worktree, mainHead
}

func TestSurfaceConflictSurfacesRealConflict(t *testing.T) {
	worktree, mainHead := conflictFixture(t)
	ctx := context.Background()
	if err := surfaceConflict(ctx, worktree, mainHead); err != nil {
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
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo,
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
	git("init", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.test")
	write("a.txt", "a\n")
	git("add", "a.txt")
	git("commit", "-m", "base")
	git("checkout", "-b", "feature")
	write("b.txt", "b\n")
	git("add", "b.txt")
	git("commit", "-m", "feature adds b")
	feature := git("rev-parse", "HEAD")
	git("checkout", "main")
	write("a.txt", "a changed\n")
	git("add", "a.txt")
	git("commit", "-m", "main changes a")
	mainHead := git("rev-parse", "HEAD")

	worktree := filepath.Join(t.TempDir(), "wt")
	git("worktree", "add", "--detach", worktree, feature)

	ctx := context.Background()
	if err := surfaceConflict(ctx, worktree, mainHead); err != nil {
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
	worktree, mainHead := conflictFixture(t)
	ctx := context.Background()
	if err := surfaceConflict(ctx, worktree, mainHead); err != nil {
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

func TestSurfaceConflictRejectsBadBase(t *testing.T) {
	worktree, _ := conflictFixture(t)
	ctx := context.Background()
	if err := surfaceConflict(ctx, worktree, "not-an-oid"); err == nil {
		t.Fatal("expected an error for a non-canonical base OID")
	}
	if err := surfaceConflict(ctx, worktree, "0000000000000000000000000000000000000000"); err == nil {
		t.Fatal("expected an error for an unavailable base OID")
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