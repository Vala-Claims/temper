package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/store"
)

// configDefaults returns the test config used by publish tests.
func configDefaults(t *testing.T) config.Config {
	t.Helper()
	return config.Defaults()
}

// publishHarness builds a temp git checkout plus a completed run in the
// store, mirroring the dispatch state publish expects. Returns the checkout
// root, the run's workspace path, and the run ID.
func publishHarness(t *testing.T) (root, workspace, runID string) {
	t.Helper()
	ctx := context.Background()
	root = t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	for _, args := range [][]string{
		{"-C", root, "-c", "user.name=Fixture", "-c", "user.email=fx@example.test", "commit", "--allow-empty", "-m", "fixture"},
		{"-C", root, "remote", "add", "origin", "git@github.com:demo/api.git"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	mgr, err := run.Open(config.Defaults(), root)
	if err != nil {
		t.Fatal(err)
	}
	workspace = filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	runID = "00000000-0000-4000-8000-000000000007"
	if err := mgr.Store.CreateRun(ctx, store.Run{
		ID: runID, Goal: "fixture", State: run.StateCompleted,
		Agent: "claude-code", Provider: "anthropic", Model: "m",
		Workspace: workspace, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	mgr.Close()
	return root, workspace, runID
}

// TestBranchNameIdentifiesIssueUnambiguously is the contract test between
// publish and handoff: the branch publish creates must be readable by
// handoff's branchIssue matcher as exactly the run's issue. Before the
// --issue flag, publish created `temper/<run-id>` (no issue at all) and
// handoff rejected every published PR ("PR branch does not identify this
// Linear issue unambiguously") — found by a pilot.
func TestBranchNameIdentifiesIssueUnambiguously(t *testing.T) {
	// Shape publish produces: temper/<issue-lower>-<uuid with dashes stripped>.
	runID := "00000000-0000-4000-8000-000000000007"
	branch := "temper/dev-887-" + strings.ReplaceAll(runID, "-", "")

	if !branchRef.MatchString(branch) {
		t.Fatalf("branch %q must satisfy branchRef", branch)
	}
	// Reproduce handoff's extraction exactly.
	refs := map[string]string{}
	for _, ref := range issueRef.FindAllString(strings.ToUpper(branch), -1) {
		refs[ref] = ref
	}
	if got := branchIssue(branch, refs); got != "DEV-887" {
		t.Fatalf("handoff matcher must yield DEV-887, got %q (refs=%v)", got, refs)
	}
	// The pre-fix branch shape had no issue at all.
	old := "temper/" + runID
	oldRefs := map[string]string{}
	for _, ref := range issueRef.FindAllString(strings.ToUpper(old), -1) {
		oldRefs[ref] = ref
	}
	if got := branchIssue(old, oldRefs); got != "" {
		t.Fatalf("old branch shape must be unidentifiable, got %q", got)
	}
}

// TestPublishIssueBranchRenamesBeforePush proves publish renames the
// dispatch-created branch to the issue-qualified name and pushes THAT.
func TestPublishIssueBranchRenamesBeforePush(t *testing.T) {
	if testing.Short() {
		t.Skip("shell fixture")
	}
	// Reuse the happy-path harness shape with a recorder.
	ctx := context.Background()
	dir, workspace, runID := publishHarness(t)

	var calls [][]string
	sha := strings.Repeat("a", 40)
	run := func(_ context.Context, name, cwd string, _ []string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		switch name {
		case "git":
			switch {
			case len(args) >= 2 && args[0] == "rev-parse" && args[1] == "--abbrev-ref":
				return []byte("temper/" + runID + "\n"), nil // dispatch-created name
			case len(args) >= 2 && args[0] == "rev-parse" && args[1] == "HEAD":
				return []byte(sha + "\n"), nil
			case len(args) >= 2 && args[0] == "remote" && args[1] == "get-url":
				return []byte("git@github.com:demo/api.git\n"), nil
			case args[0] == "branch" && args[1] == "-m":
				return nil, nil
			case args[0] == "add" || args[0] == "commit" || args[0] == "push":
				return nil, nil
			case len(args) >= 2 && args[0] == "status":
				return []byte(" M file.txt\n"), nil
			}
		case "gh":
			switch {
			case args[0] == "pr" && args[1] == "create":
				return []byte("https://github.com/demo/api/pull/77\n"), nil
			case args[0] == "pr" && args[1] == "view":
				return json.Marshal(map[string]any{
					"number": 77, "state": "OPEN",
					"headRefName": "temper/dev-887-" + strings.ReplaceAll(runID, "-", ""),
					"headRefOid":  sha, "url": "https://github.com/demo/api/pull/77",
				})
			}
		}
		return nil, fmt.Errorf("unexpected: %s %v", name, args)
	}
	got, err := publishPR(ctx, configDefaults(t), dir, PublishOptions{
		RunID: runID, Title: "t", Base: "main", Issue: "DEV-887",
	}, run)
	_ = workspace
	if err != nil {
		t.Fatalf("publishPR: %v", err)
	}
	wantBranch := "temper/dev-887-" + strings.ReplaceAll(runID, "-", "")
	if got.Branch != wantBranch {
		t.Fatalf("branch %q, want %q", got.Branch, wantBranch)
	}
	// Rename must have been issued, and push must use the NEW branch.
	var sawRename, pushedNew bool
	for _, c := range calls {
		if len(c) >= 4 && c[1] == "branch" && c[2] == "-m" && c[3] == wantBranch {
			sawRename = true
		}
		if len(c) >= 5 && c[1] == "push" && c[4] == wantBranch+":"+wantBranch {
			pushedNew = true
		}
	}
	if !sawRename {
		t.Fatalf("expected git branch -m %s in calls: %v", wantBranch, calls)
	}
	if !pushedNew {
		t.Fatalf("expected push of the issue-qualified branch: %v", calls)
	}
}

// TestPublishRejectsMalformedIssue proves a non-Linear --issue never
// reaches the branch name.
func TestPublishRejectsMalformedIssue(t *testing.T) {
	run := func(_ context.Context, _ string, _ string, _ []string, _ ...string) ([]byte, error) {
		return nil, fmt.Errorf("must not be invoked")
	}
	for _, bad := range []string{"dev-887 extra", "issue", "VAL-", "https://linear.app/x"} {
		_, err := publishPR(context.Background(), configDefaults(t), t.TempDir(), PublishOptions{
			RunID: "run-x", Title: "t", Base: "main", Issue: bad,
		}, run)
		if err == nil {
			t.Fatalf("expected rejection of --issue %q", bad)
		}
	}
}
