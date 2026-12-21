package prsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewLocations(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		git("add", "-A")
		git("-c", "user.name=Fixture", "-c", "user.email=test@example.test", "commit", "-qm", "fixture")
		return git("rev-parse", "HEAD")
	}
	write("unchanged", "unchanged\n")
	write("file name", "old\ncontext\n")
	base := commit()
	write("file name", "added\ncontext\n")
	previous := commit()
	write("file name", "added\ncontext\n++ b/unchanged\nmore")
	write("é", "changed\n")
	write(".env.test", "omitted\n")
	if err := os.Symlink("unchanged", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	job := Job{Action: "review", Base: base, Head: commit(), Previous: previous}
	for _, tc := range []struct {
		path        string
		line        int
		full, delta bool
	}{
		{"file name", 1, true, false}, {"file name", 2, false, false},
		{"file name", 3, true, true}, {"file name", 4, true, true},
		{"file name", 5, false, false}, {"é", 1, true, true},
		{"unchanged", 4, false, false}, {".env.test", 1, false, false},
		{"link", 1, false, false}, {"../file name", 1, false, false},
		{"./file name", 1, false, false}, {"file name", 0, false, false},
	} {
		for action, want := range map[string]bool{"review": tc.full, "incremental": tc.delta} {
			job.Action = action
			if got := job.ReviewLocations(t.Context(), dir, []Location{{tc.path, tc.line}}); got != want {
				t.Errorf("%s %s:%d = %v, want %v", action, tc.path, tc.line, got, want)
			}
		}
	}
	job.Action = "incremental"
	job.Previous = strings.Repeat("a", 40)
	if job.ReviewLocations(t.Context(), dir, nil) {
		t.Fatal("missing previous revision accepted")
	}
}

func TestReviewLocationsPRAddedFileWithStaleCheckout(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "old.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("-c", "user.name=Fixture", "-c", "user.email=test@example.test", "commit", "-qm", "base")
	base := git("rev-parse", "HEAD")
	if err := os.MkdirAll(filepath.Join(dir, "new"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new", "file.go"), []byte("package new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("-c", "user.name=Fixture", "-c", "user.email=test@example.test", "commit", "-qm", "add new file")
	head := git("rev-parse", "HEAD")
	git("checkout", "-q", base) // stale operator checkout: new/file.go absent
	if _, err := os.Lstat(filepath.Join(dir, "new", "file.go")); !os.IsNotExist(err) {
		t.Fatal("fixture working tree unexpectedly contains PR-added file")
	}
	job := Job{Action: "review", Base: base, Head: head}
	if !job.ReviewLocations(t.Context(), dir, []Location{{Path: "new/file.go", Line: 1}}) {
		t.Fatal("PR-added file finding rejected against stale checkout")
	}
}
