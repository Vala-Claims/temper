package vcto

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestFetchAndSelectReviewThread(t *testing.T) {
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) < 3 || args[0] != "api" || args[1] != "graphql" {
			t.Fatalf("unexpected gh args: %v", args)
		}
		return []byte(`{"data":{"repository":{"pullRequest":{"headRefOid":"` + testHead + `","reviewThreads":{"nodes":[{"id":"PRRT_one","isResolved":false,"isOutdated":false,"path":"backend/a.go","line":12,"comments":{"nodes":[{"id":"PRRC_1","body":"please fix","author":{"login":"reviewer"}},{"id":"PRRC_2","body":"also this","author":{"login":"other"}}]}},{"id":"PRRT_done","isResolved":true,"isOutdated":false,"path":"backend/a.go","line":12,"comments":{"nodes":[{"id":"PRRC_done","body":"done","author":{"login":"reviewer"}}]}},{"id":"PRRT_old","isResolved":false,"isOutdated":true,"path":"backend/a.go","line":12,"comments":{"nodes":[{"id":"PRRC_old","body":"old","author":{"login":"reviewer"}}]}},{"id":"PRRT_bad","isResolved":false,"isOutdated":false,"path":"../secret","line":12,"comments":{"nodes":[{"id":"PRRC_bad","body":"bad","author":{"login":"reviewer"}}]}}],"pageInfo":{"hasNextPage":false}}}}},"errors":[]}`), nil
	}
	head, threads, err := fetchReviewThreadsWith(context.Background(), "demo/api", 7, run)
	if err != nil || head != testHead || len(threads) != 4 {
		t.Fatalf("fetch: head=%s threads=%d err=%v", head, len(threads), err)
	}
	thread, comment, err := selectReviewThread(threads, "PRRC_2")
	if err != nil || thread.ID != "PRRT_one" || comment.NodeID != "PRRC_2" || thread.Path != "backend/a.go" || thread.Line != 12 {
		t.Fatalf("select: %+v %+v %v", thread, comment, err)
	}
	for _, id := range []string{"PRRC_done", "PRRC_old", "PRRC_bad", "missing"} {
		if _, _, err := selectReviewThread(threads, id); err == nil {
			t.Fatalf("comment %s should be rejected", id)
		}
	}
}

func TestResolveReviewThreadAndReaction(t *testing.T) {
	var calls []string
	run := func(_ context.Context, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		calls = append(calls, joined)
		if strings.Contains(joined, "resolveReviewThread") {
			if !strings.Contains(joined, "threadId=PRRT_one") {
				t.Fatalf("missing thread id: %v", args)
			}
			if strings.Contains(joined, "FALSE") {
				return []byte(`{"data":{"resolveReviewThread":{"reviewThread":{"id":"PRRT_one","isResolved":false}}},"errors":[]}`), nil
			}
			return []byte(`{"data":{"resolveReviewThread":{"reviewThread":{"id":"PRRT_one","isResolved":true}}},"errors":[]}`), nil
		}
		if strings.Contains(joined, "addReaction") {
			if !strings.Contains(joined, "subjectId=PRRC_1") || !strings.Contains(joined, "content:EYES") {
				t.Fatalf("bad reaction mutation: %v", args)
			}
			return []byte(`{"data":{"addReaction":{"reaction":{"content":"EYES"}}},"errors":[]}`), nil
		}
		t.Fatalf("unexpected gh args: %v", args)
		return nil, nil
	}
	if err := resolveReviewThreadWith(context.Background(), "PRRT_one", run); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if err := addEyesReactionWith(context.Background(), "PRRC_1", run); err != nil {
		t.Fatalf("reaction: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %v", calls)
	}
}

func TestPRCommentFixPolicyValidation(t *testing.T) {
	valid := PRCommentFixPolicy{
		Repo: "demo/api", Authors: []string{"dev"}, Branches: []string{"fix/a"},
		AllowFix: true, AllowResolve: true, Model: "spark/qwen4-35b-a3b",
		SparkOrigin: "https://spark.example.org", Verify: "test -s file.go", Worker: "r516-omp",
		Commenters: []string{"github-code-quality[bot]"},
	}
	if err := valid.validate(); err != nil {
		t.Fatalf("valid policy: %v", err)
	}
	bad := []struct {
		name   string
		mutate func(*PRCommentFixPolicy)
	}{
		{"allow_fix off", func(p *PRCommentFixPolicy) { p.AllowFix = false }},
		{"no verify", func(p *PRCommentFixPolicy) { p.Verify = "" }},
		{"bad model", func(p *PRCommentFixPolicy) { p.Model = "qwen" }},
		{"bad origin", func(p *PRCommentFixPolicy) { p.SparkOrigin = "http://x" }},
		{"bad worker", func(p *PRCommentFixPolicy) { p.Worker = "bad worker" }},
	}
	for _, tc := range bad {
		p := valid
		tc.mutate(&p)
		if err := p.validate(); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
	data, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	var decoded PRCommentFixPolicy
	if err := json.Unmarshal(data, &decoded); err != nil || decoded.Repo != valid.Repo {
		t.Fatalf("decode: %+v %v", decoded, err)
	}
	badJSON := strings.Replace(string(data), `"allow_fix":true`, `"allow_fix":true,"extra":1`, 1)
	if json.Unmarshal([]byte(badJSON), &decoded) == nil {
		t.Fatal("unknown key accepted")
	}
}

func TestCommentFixChangedFiles(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "file.go"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("-c", "user.name=F", "-c", "user.email=f@test", "commit", "-qm", "base")
	head := strings.TrimSpace(func() string {
		out, _ := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
		return string(out)
	}())
	if err := os.WriteFile(filepath.Join(dir, "file.go"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "temper-pr-report.md"), []byte("report\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := commentFixChangedFiles(context.Background(), dir, head, "file.go"); err != nil {
		t.Fatalf("expected exact change: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "extra.go"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := commentFixChangedFiles(context.Background(), dir, head, "file.go"); err == nil {
		t.Fatal("extra untracked file accepted")
	}
}

func TestCommentFixAllowlists(t *testing.T) {
	if !commentBranchAllowed([]string{"*"}, "any-branch") || commentBranchAllowed([]string{"fix/a"}, "fix/b") || !commentBranchAllowed([]string{"fix/a"}, "fix/a") {
		t.Fatal("branch allowlist/wildcard mismatch")
	}
	if got := pushBranches([]string{"*"}, "fix/a"); len(got) != 1 || got[0] != "fix/a" {
		t.Fatalf("wildcard push branches = %v", got)
	}
	if !commenterAllowed([]string{"github-code-quality[bot]"}, "GitHub-Code-Quality[bot]") || commenterAllowed([]string{"github-code-quality[bot]"}, "human") {
		t.Fatal("commenter allowlist mismatch")
	}
}

func TestAssessHeadChecks(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name   string
		head   string
		checks []headCheck
		want   string
	}{
		{"all success", sha, []headCheck{{Conclusion: "SUCCESS"}, {State: "SUCCESS"}}, ciGreen},
		{"skipped and neutral pass", sha, []headCheck{{Conclusion: "SKIPPED"}, {Conclusion: "NEUTRAL"}}, ciGreen},
		{"one failure is red", sha, []headCheck{{Conclusion: "SUCCESS"}, {Conclusion: "FAILURE"}}, ciRed},
		{"statuscontext error is red", sha, []headCheck{{State: "ERROR"}}, ciRed},
		{"timed out is red", sha, []headCheck{{Conclusion: "TIMED_OUT"}}, ciRed},
		{"in progress is pending", sha, []headCheck{{Status: "IN_PROGRESS"}, {Conclusion: "SUCCESS"}}, ciPending},
		{"queued checkrun is pending", sha, []headCheck{{Status: "QUEUED"}}, ciPending},
		{"pending context is pending", sha, []headCheck{{State: "PENDING"}}, ciPending},
		{"empty rollup is pending", sha, nil, ciPending},
		{"head moved", strings.Repeat("b", 40), []headCheck{{Conclusion: "SUCCESS"}}, ciHeadMoved},
		{"head match is case-insensitive", strings.ToUpper(sha), []headCheck{{Conclusion: "SUCCESS"}}, ciGreen},
	} {
		if got := assessHeadChecks(tc.head, sha, tc.checks); got != tc.want {
			t.Fatalf("%s: assessHeadChecks = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWaitForHeadChecks(t *testing.T) {
	origFetch, origPoll := fetchHeadCheckRollup, prCheckPollInterval
	defer func() { fetchHeadCheckRollup, prCheckPollInterval = origFetch, origPoll }()
	prCheckPollInterval = time.Millisecond
	sha := strings.Repeat("a", 40)

	calls := 0
	fetchHeadCheckRollup = func(context.Context, string, int) (string, []headCheck, error) {
		calls++
		if calls < 3 {
			return sha, []headCheck{{Status: "IN_PROGRESS"}}, nil
		}
		return sha, []headCheck{{Conclusion: "SUCCESS"}}, nil
	}
	outcome, err := waitForHeadChecks(context.Background(), "o/r", 1, sha, time.Second)
	if err != nil || outcome != ciGreen || calls != 3 {
		t.Fatalf("pending->green: %q %v calls=%d", outcome, err, calls)
	}

	fetchHeadCheckRollup = func(context.Context, string, int) (string, []headCheck, error) {
		return sha, []headCheck{{Status: "QUEUED"}}, nil
	}
	outcome, err = waitForHeadChecks(context.Background(), "o/r", 1, sha, 5*time.Millisecond)
	if err != nil || outcome != ciTimeout {
		t.Fatalf("never concludes: %q %v, want timeout", outcome, err)
	}

	fetchHeadCheckRollup = func(context.Context, string, int) (string, []headCheck, error) {
		return strings.Repeat("b", 40), []headCheck{{Conclusion: "SUCCESS"}}, nil
	}
	outcome, err = waitForHeadChecks(context.Background(), "o/r", 1, sha, time.Second)
	if err != nil || outcome != ciHeadMoved {
		t.Fatalf("head moved: %q %v", outcome, err)
	}
}

func TestCommentFixCIPolicyValidation(t *testing.T) {
	base := map[string]any{
		"repo": "o/r", "authors": []string{"a"}, "branches": []string{"main"},
		"allow_fix": true, "allow_resolve": true, "wait_for_ci": true, "ci_timeout_minutes": 15,
		"model": "spark/m", "spark_origin": "https://x", "verify": "true", "worker": "w1", "commenters": []string{"bot"},
	}
	mustPolicy := func(t *testing.T, modifications map[string]any) PRCommentFixPolicy {
		t.Helper()
		doc := map[string]any{}
		for k, v := range base {
			doc[k] = v
		}
		for k, v := range modifications {
			doc[k] = v
		}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		var p PRCommentFixPolicy
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := mustPolicy(t, nil)
	if !p.WaitForCI || p.CITimeoutMinutes != 15 {
		t.Fatalf("wait_for_ci fields not decoded: %+v", p)
	}
	if err := p.validate(); err != nil {
		t.Fatalf("valid CI policy rejected: %v", err)
	}
	if err := mustPolicy(t, map[string]any{"ci_timeout_minutes": 61}).validate(); err == nil {
		t.Fatal("ci_timeout_minutes=61 must be rejected")
	}
	if err := mustPolicy(t, map[string]any{"ci_timeout_minutes": -1}).validate(); err == nil {
		t.Fatal("ci_timeout_minutes=-1 must be rejected")
	}

	// Legacy policy files (written before wait_for_ci existed) must still
	// decode, with the CI gate off.
	legacy := map[string]any{}
	for k, v := range base {
		legacy[k] = v
	}
	delete(legacy, "wait_for_ci")
	delete(legacy, "ci_timeout_minutes")
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var legacyPolicy PRCommentFixPolicy
	if err := json.Unmarshal(data, &legacyPolicy); err != nil {
		t.Fatalf("legacy policy without CI keys rejected: %v", err)
	}
	if legacyPolicy.WaitForCI || legacyPolicy.CITimeoutMinutes != 0 {
		t.Fatalf("legacy policy must default the CI gate off: %+v", legacyPolicy)
	}
	if err := legacyPolicy.validate(); err != nil {
		t.Fatalf("legacy policy must validate: %v", err)
	}

	// Wrongly-typed optional keys are still rejected.
	for _, key := range []string{"wait_for_ci", "ci_timeout_minutes"} {
		doc := map[string]any{}
		for k, v := range base {
			doc[k] = v
		}
		doc[key] = "yes"
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		var bad PRCommentFixPolicy
		if json.Unmarshal(data, &bad) == nil {
			t.Fatalf("%s with wrong type accepted", key)
		}
	}
}
