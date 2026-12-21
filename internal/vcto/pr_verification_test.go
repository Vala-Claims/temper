package vcto

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func mustReadRemediation(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// An empty or unavailable diff must never become eligible remediation output.
func TestRemediationPatchBoundaries(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	run("init", "-b", "main")
	run("-c", "user.name=F", "-c", "user.email=f@t.test", "commit", "--allow-empty", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "target.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "target.txt")
	run("-c", "user.name=F", "-c", "user.email=f@t.test", "commit", "-m", "target")
	head := strings.TrimSpace(run("rev-parse", "HEAD"))
	// Untouched worktree: the diff is empty and must be rejected outright.
	patch, err := remediationPatch(t.Context(), repo, head, "target.txt")
	if err == nil || patch != nil {
		t.Fatalf("empty patch accepted: %q %v", patch, err)
	}
	// A path outside the diff is not remediation evidence either.
	if _, err := remediationPatch(t.Context(), repo, head, "absent.txt"); err == nil {
		t.Fatal("absent path accepted")
	}
	if err := os.WriteFile(filepath.Join(repo, "target.txt"), []byte("fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patch, err = remediationPatch(t.Context(), repo, head, "target.txt")
	if err != nil || !strings.Contains(string(patch), "+fixed") {
		t.Fatalf("content patch missing: %q %v", patch, err)
	}
	// The patch is bound to the finding's path: a stray edit elsewhere in the
	// worktree must not ride along.
	if err := os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("stray\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patch, err = remediationPatch(t.Context(), repo, head, "target.txt")
	if err != nil || strings.Contains(string(patch), "stray") {
		t.Fatalf("patch escaped its path: %q %v", patch, err)
	}
}
