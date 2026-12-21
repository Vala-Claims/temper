package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/store"
)

func TestPublishPRHappyPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixtures")
	}
	ctx := context.Background()
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	for _, args := range [][]string{
		{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fx@example.test", "commit", "--allow-empty", "-m", "fixture"},
		{"-C", dir, "remote", "add", "origin", "git@github.com:demo/api.git"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	cfg := config.Defaults()
	mgr, err := run.Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close() })
	workspace := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	stored := store.Run{
		ID:        "run-fixture-1",
		Goal:      "do the thing",
		State:     run.StateCompleted,
		Agent:     "codex",
		Provider:  "openai",
		Model:     "test-model",
		Workspace: workspace,
		CreatedAt: time.Now().UTC(),
	}
	if err := mgr.Store.CreateRun(ctx, stored); err != nil {
		t.Fatal(err)
	}
	mgr.Close()
	calls := [][]string{}
	run := func(_ context.Context, name, cwd string, env []string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name, cwd}, args...))
		switch name {
		case "git":
			switch {
			case len(args) >= 2 && args[0] == "rev-parse" && args[1] == "--abbrev-ref":
				return []byte("temper/run-fixture-1\n"), nil
			case len(args) >= 2 && args[0] == "remote" && args[1] == "get-url":
				return []byte("git@github.com:demo/api.git\n"), nil
			case len(args) == 2 && args[0] == "add":
				return nil, nil
			case len(args) == 2 && args[0] == "status":
				return []byte(" M file.txt\n"), nil
			case len(args) >= 2 && args[0] == "commit":
				if len(env) != 0 || args[1] != "-m" {
					t.Fatal("publish should use Git's configured identity and signing defaults")
				}
				return nil, nil
			case len(args) >= 2 && args[0] == "rev-parse" && args[1] == "HEAD":
				return []byte(strings.Repeat("a", 40) + "\n"), nil
			case len(args) >= 4 && args[0] == "push":
				return nil, nil
			}
		case "gh":
			switch {
			case len(args) >= 2 && args[0] == "pr" && args[1] == "create":
				return []byte("Creating pull request for temper/run-fixture-1 into main in demo/api\n\nhttps://github.com/demo/api/pull/42\n"), nil
			case len(args) >= 2 && args[0] == "pr" && args[1] == "view":
				return json.Marshal(map[string]any{
					"number":      42,
					"state":       "OPEN",
					"headRefName": "temper/run-fixture-1",
					"headRefOid":  strings.Repeat("a", 40),
					"url":         "https://github.com/demo/api/pull/42",
				})
			}
		}
		return nil, fmt.Errorf("unexpected command: %s %v", name, args)
	}
	published, err := publishPR(ctx, cfg, dir, PublishOptions{RunID: "run-fixture-1", Title: "Do the thing", Base: "main", Body: "fixture body"}, run)
	if err != nil {
		t.Fatalf("publishPR: %v", err)
	}
	if published.PR != 42 || published.Repo != "demo/api" || published.Branch != "temper/run-fixture-1" || published.Head != strings.Repeat("a", 40) || published.URL != "https://github.com/demo/api/pull/42" || published.State != "OPEN" {
		t.Fatalf("unexpected result: %+v", published)
	}
	// An explicit identity overrides just the requested values. A failed
	// commit (including signing or hook failure) must never trigger a push.
	attempts := 0
	failCommit := func(ctx context.Context, name, cwd string, env []string, args ...string) ([]byte, error) {
		if args[0] == "commit" {
			attempts++
			if strings.Join(env, ",") != "GIT_AUTHOR_NAME=Agent,GIT_COMMITTER_NAME=Agent" {
				t.Fatal("unexpected identity overrides")
			}
			return nil, fmt.Errorf("signing failed")
		}
		if args[0] == "push" || name == "gh" {
			t.Fatal("published after failed commit")
		}
		return run(ctx, name, cwd, env, args...)
	}
	_, err = publishPR(ctx, cfg, dir, PublishOptions{RunID: stored.ID, Title: "Retry", Base: "main", Author: "Agent"}, failCommit)
	if err == nil || !strings.Contains(err.Error(), "signing failed") || attempts != 1 {
		t.Fatalf("commit failure: attempts=%d err=%v", attempts, err)
	}
	// Spot-check the commit and PR create commands were issued.
	saw := map[string]bool{}
	for _, c := range calls {
		if len(c) < 3 {
			continue
		}
		key := c[0] + ":" + c[2]
		saw[key] = true
	}
	for _, want := range []string{"git:add", "git:commit", "git:push", "gh:pr"} {
		if !saw[want] {
			t.Fatalf("missing %s call in %v", want, calls)
		}
	}
}

func TestPublishPRValidatesRunState(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fx@example.test", "commit", "--allow-empty", "-m", "fixture").CombinedOutput(); err != nil {
		t.Fatalf("commit: %v %s", err, out)
	}
	cfg := config.Defaults()
	mgr, err := run.Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close() })
	workspace := t.TempDir()
	stored := store.Run{
		ID:        "run-exec",
		Goal:      "incomplete",
		State:     run.StateExecuting,
		Agent:     "codex",
		Provider:  "openai",
		Model:     "test-model",
		Workspace: workspace,
		CreatedAt: time.Now().UTC(),
	}
	if err := mgr.Store.CreateRun(ctx, stored); err != nil {
		t.Fatal(err)
	}
	mgr.Close()
	shouldNotCall := func(_ context.Context, _, _ string, _ []string, _ ...string) ([]byte, error) {
		return nil, fmt.Errorf("runner should not be called")
	}
	_, err = publishPR(ctx, cfg, dir, PublishOptions{RunID: "run-exec", Title: "nope", Base: "main"}, shouldNotCall)
	if err == nil || !strings.Contains(err.Error(), "not in") {
		t.Fatalf("expected state-rejection error, got %v", err)
	}
}

func TestParseGitHubOriginRepo(t *testing.T) {
	for _, tc := range []struct {
		url, want string
		fail      bool
	}{
		{"git@github.com:demo/api.git", "demo/api", false},
		{"ssh://git@github.com/demo/api.git", "demo/api", false},
		{"https://github.com/demo/api", "demo/api", false},
		{"https://gitlab.com/demo/api.git", "", true},
		{"", "", true},
	} {
		t.Run(tc.url, func(t *testing.T) {
			got, err := parseGitHubOriginRepo(tc.url)
			if tc.fail {
				if err == nil {
					t.Fatalf("want error for %q", tc.url)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("parse(%q) = %q, %v", tc.url, got, err)
			}
		})
	}
}

func TestParsePRNumberFromURL(t *testing.T) {
	n, err := parsePRNumberFromURL("https://github.com/demo/api/pull/42", "demo/api")
	if err != nil || n != 42 {
		t.Fatalf("got %d, %v", n, err)
	}
	if _, err := parsePRNumberFromURL("https://github.com/other/repo/pull/42", "demo/api"); err == nil {
		t.Fatal("expected mismatch error")
	}
	if _, err := parsePRNumberFromURL("https://github.com/demo/api/issues/42", "demo/api"); err == nil {
		t.Fatal("expected pattern error")
	}
}
