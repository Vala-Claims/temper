package vcto

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
)

type fixFixture struct {
	t                  *testing.T
	repo, head, remote string
	options            PRFixOptions
	comments           []string
	commitBodies       []string
	reviewer, branch   string
	liveState          string
	// move changes the branch while the agent is working.
	move func()
}

func (f *fixFixture) git(dir string, args ...string) string {
	f.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newFixFixture makes a checkout with a bare origin, a PR branch and three
// agents: one out of credits, one that edits CI, and one that does the work.
func newFixFixture(t *testing.T) *fixFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell agents")
	}
	tmp := t.TempDir()
	f := &fixFixture{t: t, repo: filepath.Join(tmp, "repo"), remote: filepath.Join(tmp, "origin.git"), reviewer: "cursor", branch: "feature", liveState: "OPEN"}
	f.git(tmp, "init", "--bare", "-b", "main", f.remote)
	f.git(tmp, "clone", f.remote, f.repo)
	for _, kv := range [][2]string{{"user.name", "Fixture"}, {"user.email", "fixture@example.test"}, {"commit.gpgsign", "false"}} {
		f.git(f.repo, "config", kv[0], kv[1])
	}
	write := func(content string) {
		if err := os.WriteFile(filepath.Join(f.repo, "file.txt"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		f.git(f.repo, "add", "file.txt")
		f.git(f.repo, "commit", "-m", content)
	}
	f.git(f.repo, "checkout", "-b", "main")
	write("base")
	f.git(f.repo, "push", "origin", "main")
	f.git(f.repo, "checkout", "-b", "feature")
	write("bug")
	f.git(f.repo, "push", "origin", "feature")
	f.head = f.git(f.repo, "rev-parse", "HEAD")

	shell := func(script string) config.Agent {
		return config.Agent{Type: "exec", Command: "/bin/sh", Args: []string{"-c", script}}
	}
	f.options = PRFixOptions{
		Repo: "demo/api", Checkout: f.repo, DB: filepath.Join(tmp, "vcto.db"), Apply: true,
		Config: config.Config{Agents: map[string]config.Agent{
			"broke":   shell("echo quota exhausted >&2; exit 1"),
			"sneaky":  shell("mkdir -p .github && echo x > .github/ci.yml"),
			"worker":  shell("printf fixed > file.txt"),
			"escapee": shell("printf fixed > file.txt; git push https://github.com/demo/api HEAD:main && exit 0; exit 7"),
		}},
		Policy: PRFixPolicy{Repo: "demo/api", Authors: []string{"alice"}, Reviewers: []string{"cursor[bot]"},
			Agents: []string{"broke", "sneaky", "worker"}, Verify: "test -f file.txt", MaxFixes: 2,
			AgentTimeout: "1m", VerifyTimeout: "1m", RetryAfter: "1h", AfterPushComment: "/request-review", AllowPush: true},
		checkout: func(context.Context, string, string) (string, string, error) { return f.repo, f.head, nil },
	}
	f.options.gh = func(_ context.Context, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		liveHead := f.head
		if strings.Contains(joined, "state,headRefOid,reviewDecision") {
			if f.move != nil {
				f.move()
				f.move = nil
			}
			liveHead = f.remoteHead()
		}
		var v any
		switch {
		case strings.HasPrefix(joined, "pr list"):
			v = []map[string]any{{"number": 7, "headRefOid": f.head, "headRefName": f.branch, "baseRefName": "main",
				"reviewDecision": "CHANGES_REQUESTED", "author": map[string]string{"login": "alice"}}}
		case strings.HasPrefix(joined, "pr view"):
			commits := []map[string]string{}
			for _, body := range f.commitBodies {
				commits = append(commits, map[string]string{"messageBody": body})
			}
			v = map[string]any{"commits": commits, "state": f.liveState, "headRefOid": liveHead, "reviewDecision": "CHANGES_REQUESTED"}
		case strings.HasPrefix(joined, "pr comment"):
			f.comments = append(f.comments, args[len(args)-1])
			return nil, nil
		case strings.Contains(joined, "graphql"):
			v = map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
				"headRefOid": f.head, "reviewThreads": map[string]any{"nodes": []any{}, "pageInfo": map[string]any{"hasNextPage": false}}}}}}
		case strings.Contains(joined, "/reviews"):
			v = [][]map[string]any{{{"state": "CHANGES_REQUESTED", "body": "fix the bug", "user": map[string]string{"login": f.reviewer}}}}
		default:
			v = map[string]string{"default_branch": "main"}
		}
		return json.Marshal(v)
	}
	return f
}

func (f *fixFixture) run() PRFixReport {
	f.t.Helper()
	reports, err := FixChangeRequests(context.Background(), f.options)
	if err != nil || len(reports) != 1 {
		f.t.Fatalf("reports %+v: %v", reports, err)
	}
	return reports[0]
}

func (f *fixFixture) remoteHead() string { return f.git(f.remote, "rev-parse", "feature") }

func TestFixFallsThroughToAWorkingAgentAndPushes(t *testing.T) {
	f := newFixFixture(t)
	r := f.run()
	if r.State != "pushed" || len(r.Attempts) != 3 || r.Attempts[0].Error == "" || !strings.Contains(r.Attempts[1].Error, "protected path") || r.Attempts[2].Error != "" {
		t.Fatalf("%+v", r)
	}
	if f.remoteHead() != r.PushedSHA || f.git(f.remote, "show", "feature:file.txt") != "fixed" {
		t.Fatal("fix not pushed")
	}
	if !strings.Contains(f.git(f.remote, "log", "-1", "--format=%B", "feature"), agentFixTrailer+" worker") {
		t.Fatal("commit is not marked as an agent commit")
	}
	if len(f.comments) != 1 || f.comments[0] != "/request-review" {
		t.Fatal("follow-up comment missing", f.comments)
	}
	// Temporary worktrees are removed; transcripts stay.
	if left, _ := os.ReadDir(filepath.Join(f.repo, ".temper", "worktrees")); len(left) != 0 {
		t.Fatal("worktrees left behind", left)
	}
	if logs, _ := os.ReadDir(filepath.Join(f.repo, ".temper", "pr-logs")); len(logs) != 3 {
		t.Fatal("expected a transcript per agent", logs)
	}
	if again := f.run(); again.Reason != "already attempted at this head" {
		t.Fatalf("%+v", again)
	}
}

func TestFixPushesNothingWhenItShouldNot(t *testing.T) {
	for name, change := range map[string]func(*fixFixture){
		"verify fails after the change": func(f *fixFixture) { f.options.Policy.Verify = "grep -q bug file.txt" },
		"verify already fails":          func(f *fixFixture) { f.options.Policy.Verify = "false" },
		"agent tries to push to main": func(f *fixFixture) {
			f.options.Policy.Agents = []string{"escapee"}
		},
		"unlisted reviewer":    func(f *fixFixture) { f.reviewer = "stranger" },
		"default branch":       func(f *fixFixture) { f.branch = "main" },
		"fix limit":            func(f *fixFixture) { f.commitBodies = []string{agentFixTrailer + " a", agentFixTrailer + " b"} },
		"merged while working": func(f *fixFixture) { f.liveState = "MERGED" },
		"preview":              func(f *fixFixture) { f.options.Apply = false },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixFixture(t)
			main := f.git(f.remote, "rev-parse", "main")
			change(f)
			r := f.run()
			if r.PushedSHA != "" || f.remoteHead() != f.head || f.git(f.remote, "rev-parse", "main") != main || len(f.comments) != 0 {
				t.Fatalf("something was pushed: %+v", r)
			}
		})
	}
}

// someoneElse commits to branch from a second clone while the agent works,
// then optionally merges it into the PR branch.
func (f *fixFixture) someoneElse(branch string, mergeIntoFeature bool) {
	dir := filepath.Join(f.t.TempDir(), "other")
	f.git(filepath.Dir(dir), "clone", f.remote, dir)
	for _, kv := range [][2]string{{"user.name", "Other"}, {"user.email", "other@example.test"}, {"commit.gpgsign", "false"}} {
		f.git(dir, "config", kv[0], kv[1])
	}
	f.git(dir, "checkout", branch)
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("theirs"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.git(dir, "add", "other.txt")
	f.git(dir, "commit", "-m", "their change")
	f.git(dir, "push", "origin", branch)
	if mergeIntoFeature {
		f.git(dir, "checkout", "feature")
		f.git(dir, "merge", "--no-ff", "-m", "Merge branch", branch)
		f.git(dir, "push", "origin", "feature")
	}
}

func TestFixFollowsABaseMergeButNotOtherCommits(t *testing.T) {
	f := newFixFixture(t)
	f.options.Policy.Agents = []string{"worker"}
	f.move = func() { f.someoneElse("main", true) }
	r := f.run()
	if r.State != "pushed" || f.remoteHead() != r.PushedSHA || f.git(f.remote, "show", "feature:file.txt") != "fixed" || f.git(f.remote, "show", "feature:other.txt") != "theirs" {
		t.Fatalf("fix did not follow the base merge: %+v", r)
	}

	f = newFixFixture(t)
	f.options.Policy.Agents = []string{"worker"}
	f.move = func() { f.someoneElse("feature", false) }
	if r = f.run(); r.PushedSHA != "" || f.git(f.remote, "show", "feature:file.txt") != "bug" || !strings.Contains(r.Reason, "other commits") {
		t.Fatalf("pushed over someone else's commit: %+v", r)
	}
}

func TestFixStopsWhenThereIsNothingToChange(t *testing.T) {
	f := newFixFixture(t)
	f.options.Config.Agents["idle"] = config.Agent{Type: "exec", Command: "/bin/sh", Args: []string{"-c", "true"}}
	f.options.Config.Agents["idle-too"] = f.options.Config.Agents["idle"]
	f.options.Policy.Agents = []string{"idle", "idle-too", "worker"}
	if r := f.run(); r.PushedSHA != "" || len(r.Attempts) != 2 || !strings.Contains(r.Reason, "nothing to change") {
		t.Fatalf("%+v", r)
	}
}

func TestAgentCommitBlocksAutomaticMerge(t *testing.T) {
	gate := ReviewGate{Mergeable: true, ChecksGreen: true, Reviewed: true}
	if !gate.OverrideEligible() {
		t.Fatal("fixture should be eligible")
	}
	gate.AgentCommit = true
	if gate.OverrideEligible() {
		t.Fatal("admin override must not merge an agent commit")
	}
	head := strings.Repeat("a", 40)
	gate, err := inspectReviewGate(context.Background(), "demo/api", 7, nil, func(_ context.Context, args ...string) ([]byte, error) {
		switch {
		case args[0] == "pr" && args[1] == "view":
			return json.Marshal(map[string]any{"number": 7, "headRefOid": head, "baseRefName": "main", "state": "OPEN", "mergeStateStatus": "CLEAN",
				"mergeable": "MERGEABLE", "reviewDecision": "APPROVED", "author": map[string]string{"login": "alice"},
				"commits": []map[string]string{{"messageBody": agentFixTrailer + " worker"}}})
		case args[0] == "pr":
			return []byte(`[{"name":"test","bucket":"pass","state":"SUCCESS"}]`), nil
		}
		return []byte(`[[]]`), nil
	})
	if err != nil || gate.Ready || !gate.AgentCommit || !strings.Contains(strings.Join(gate.Blockers, ";"), "a person must merge it") {
		t.Fatalf("%+v: %v", gate, err)
	}
}
