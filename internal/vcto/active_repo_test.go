package vcto

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func stringPtr(s string) *string { return &s }

func TestResolveActiveRepoPrecedence(t *testing.T) {
	configRepo := "demo/configured"
	stubRemote := func(url string, err error) remoteReader {
		return func(_ context.Context, _ string) (string, error) { return url, err }
	}
	for _, tc := range []struct {
		name       string
		cwd        string
		override   string
		config     *string
		remoteURL  string
		remoteErr  error
		wantRepo   string
		wantSource string
	}{
		{"flag wins", "/tmp/demo", "demo/flag", &configRepo, "git@github.com:demo/git.git", nil, "demo/flag", "flag"},
		{"config beats git", "/tmp/demo", "", &configRepo, "git@github.com:demo/git.git", nil, "demo/configured", "config"},
		{"git used when no config", "/tmp/demo", "", nil, "git@github.com:demo/git.git", nil, "demo/git", "git"},
		{"git ignored when cwd empty", "", "", nil, "git@github.com:demo/git.git", nil, DefaultActiveRepo, "default"},
		{"git remote error falls through", "/tmp/demo", "", nil, "", fmt.Errorf("not a git repo"), DefaultActiveRepo, "default"},
		{"non github remote falls through", "/tmp/demo", "", nil, "https://gitlab.com/demo/git.git", nil, DefaultActiveRepo, "default"},
		{"shipped default", "/tmp/demo", "", nil, "", nil, DefaultActiveRepo, "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveActiveRepo(context.Background(), tc.cwd, tc.override, tc.config, stubRemote(tc.remoteURL, tc.remoteErr))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Repo != tc.wantRepo || got.Source != tc.wantSource {
				t.Fatalf("got %+v, want repo=%q source=%q", got, tc.wantRepo, tc.wantSource)
			}
		})
	}
}

func TestResolveActiveRepoRejectsInvalidInput(t *testing.T) {
	stubRemote := func(_ context.Context, _ string) (string, error) { return "", fmt.Errorf("unused") }
	for _, tc := range []struct {
		name     string
		override string
		config   *string
		errHint  string
	}{
		{"bad override", "not-a-repo", nil, "--repo"},
		{"empty config", "", stringPtr(""), "vcto.default_repo"},
		{"invalid config", "", stringPtr("no-slash"), "vcto.default_repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolveActiveRepo(context.Background(), "/tmp/demo", tc.override, tc.config, stubRemote)
			if err == nil || !strings.Contains(err.Error(), tc.errHint) {
				t.Fatalf("want %q in error, got %v", tc.errHint, err)
			}
		})
	}
}

func TestResolveActiveRepoFromRealGit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on POSIX shell semantics for git fixture")
	}
	dir := t.TempDir()
	for _, args := range [][]string{
		{"-C", dir, "init", "-b", "main"},
		{"-C", dir, "remote", "add", "origin", "git@github.com:demo/api.git"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	resolved, err := ResolveActiveRepo(context.Background(), dir, "", nil)
	if err != nil {
		t.Fatalf("ResolveActiveRepo: %v", err)
	}
	if resolved.Repo != "demo/api" || resolved.Source != "git" {
		t.Fatalf("got %+v, want demo/api from git", resolved)
	}
}

// TestErrNoActiveRepoNotReturned documents the current behavior: because the
// shipped default is always valid, ResolveActiveRepo never returns
// ErrNoActiveRepo. If someone removes the shipped default, this test fails
// and forces an explicit decision about the new semantics.
func TestErrNoActiveRepoNotReturned(t *testing.T) {
	stubRemote := func(_ context.Context, _ string) (string, error) { return "", fmt.Errorf("none") }
	got, err := resolveActiveRepo(context.Background(), "", "", nil, stubRemote)
	if err != nil || got.Repo != DefaultActiveRepo {
		t.Fatalf("expected shipped default, got %+v %v", got, err)
	}
}
