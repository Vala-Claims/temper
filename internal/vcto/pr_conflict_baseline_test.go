package vcto

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestConflictWorkerChanges(t *testing.T) {
	ctx := context.Background()
	wt := conflictFixture(t)
	repo := filepath.Join(filepath.Dir(wt), "repo")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir, name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 764 {
		write(repo, fmt.Sprintf("base-%d", i), "incoming\n")
	}
	git(repo, "add", ".")
	git(repo, "commit", "-m", "large incoming merge")
	git(repo, "push", "origin", "main")
	head := git(wt, "rev-parse", "HEAD")
	if err := surfaceConflict(ctx, wt, "main"); err != nil {
		t.Fatal(err)
	}
	baseline, err := captureConflict(ctx, wt)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) []string {
		t.Helper()
		got, paths, reason, err := verifyWorkerChanges(ctx, repo, wt, head, "", baseline)
		if err != nil || got != want {
			t.Fatalf("want %s, got %s (%s): %v", want, got, reason, err)
		}
		if (git(wt, "ls-files", "-u") == "") != (want == "completed") {
			t.Fatalf("unexpected index state for %s", want)
		}
		return paths
	}
	check("needs_input")
	write(wt, "file.txt", "resolved\n")
	check("needs_input") // no report
	write(wt, prRemediationReport, "resolved file.txt")
	for i := range maxRemediationFiles {
		write(wt, fmt.Sprintf("base-%d", i), "edited\n")
	}
	if paths := check("failed"); len(paths) != maxRemediationFiles+1 {
		t.Fatalf("counted %d worker paths", len(paths))
	}
	for i := 1; i < maxRemediationFiles; i++ {
		write(wt, fmt.Sprintf("base-%d", i), "incoming\n")
	}
	git(wt, "add", "base-0")
	check("needs_input") // index tampering
	git(wt, "restore", "--staged", "--source=MERGE_HEAD", "base-0")
	if paths := check("completed"); !slices.Equal(paths, []string{"base-0", "file.txt"}) {
		t.Fatalf("unexpected changes: %v", paths)
	}
	if git(wt, "show", ":file.txt") != "resolved" || git(wt, "show", ":base-0") != "incoming" || git(wt, "rev-parse", "HEAD") != head {
		t.Fatal("expected only the conflict resolution staged and no commit")
	}
}
