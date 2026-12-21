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

func TestMergeBranchIssue(t *testing.T) {
	for branch, want := range map[string]string{
		"codex/dev-793-sandbox-webhook": "DEV-793",
		"dev/dev-817-remediate":         "DEV-817",
		"fix-without-issue":             "",
		"val-123-val-456":               "",
		"VAL-123":                       "VAL-123",
	} {
		if got := mergeBranchIssue(branch); got != want {
			t.Errorf("branch %q: got %q want %q", branch, got, want)
		}
	}
}

func TestFetchMergeEvidence(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n[ \"$1 $2\" = 'pr view' ] || exit 1\nprintf '%s\\n' \"$MERGE_FIXTURE\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	head := strings.Repeat("a", 40)
	t.Setenv("MERGE_FIXTURE", `{"number":7,"state":"MERGED","headRefOid":"`+head+`","headRefName":"codex/val-123-fix","baseRefName":"main","mergedAt":"2026-12-17T06:00:00Z","mergedBy":{"login":"jc"},"mergeCommit":{"oid":"`+strings.Repeat("b", 40)+`"},"reviewDecision":"APPROVED","statusCheckRollup":[{"__typename":"CheckRun","name":"CI","conclusion":"SUCCESS"},{"__typename":"StatusContext","context":"old","state":"SUCCESS"}]}`)
	ev, err := fetchMergeEvidence(context.Background(), "demo/api", 7, head)
	if err != nil || !ev.Merged || ev.Head != head || ev.MergeSHA != strings.Repeat("b", 40) || ev.ReviewDecision != "APPROVED" || len(ev.Checks) != 2 || ev.MergedBy != "jc" || len(ev.Missing) != 0 {
		t.Fatalf("unexpected evidence: %+v err=%v", ev, err)
	}
	t.Setenv("MERGE_FIXTURE", `{"number":7,"state":"OPEN","headRefOid":"`+head+`"}`)
	if ev, err = fetchMergeEvidence(context.Background(), "demo/api", 7, head); err != nil || ev.Merged || len(ev.Missing) == 0 {
		t.Fatalf("expected missing-evidence blockers: %+v err=%v", ev, err)
	}
	t.Setenv("MERGE_FIXTURE", `not json`)
	if ev, err = fetchMergeEvidence(context.Background(), "demo/api", 7, head); err != nil || ev.Merged || len(ev.Missing) == 0 {
		t.Fatalf("expected malformed blocker: %+v err=%v", ev, err)
	}
}

func TestReconcileMergeEvidenceBlocker(t *testing.T) {
	ev := prMergeEvidence{Number: 7, Head: strings.Repeat("a", 40), Merged: true, Missing: []string{"PR has no approved review decision"}}
	state, reason, err := reconcileMergeEvidence(context.Background(), "", "", ev, nil)
	if err != nil || state != "no_unique_branch_issue" {
		t.Fatalf("expected ambiguous blocker: %s reason=%q err=%v", state, reason, err)
	}
	state, reason, err = reconcileMergeEvidence(context.Background(), "", "VAL-123", ev, nil)
	if err != nil || state != "linear_profile_required" {
		t.Fatalf("expected profile blocker: %s reason=%q err=%v", state, reason, err)
	}
}

func TestPRDispatchReconcilePreview(t *testing.T) {
	dir := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(git, append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-m", "init")
	run("remote", "add", "origin", "git@github.com:demo/api.git")
	out, err := exec.Command(git, "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(out))
	script := `#!/bin/sh
case "$*" in
  *"pr view"*) printf '%s\n' "$MERGE_FIXTURE" ;;
  *"api graphql"*) printf '%s\n' "$PR_FIXTURE" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MERGE_FIXTURE", `{"number":7,"state":"MERGED","headRefOid":"`+head+`","headRefName":"codex/val-123-fix","baseRefName":"main","mergedAt":"2026-12-17T06:00:00Z","mergedBy":{"login":"jc"},"mergeCommit":{"oid":"`+strings.Repeat("b", 40)+`"},"reviewDecision":"APPROVED","statusCheckRollup":[{"__typename":"CheckRun","name":"CI","conclusion":"SUCCESS"}]}`)
	fixture := strings.NewReplacer("acme/demo", "demo/api", strings.Repeat("a", 40), head).Replace(activityFixture)
	node := strings.TrimSuffix(strings.SplitN(fixture, `"nodes":[`, 2)[1], `]}}}}`)
	live := `{"data":{"repository":{"nameWithOwner":"demo/api","pullRequest":{"author":{"login":"dev"},"headRefName":"codex/val-123-fix","baseRefOid":"` + head + `","isCrossRepository":false,` + node[1:] + `}}}`
	// The fixture PR has an issue ref so reconciliation can resolve one issue.
	t.Setenv("PR_FIXTURE", live)
	state := filepath.Join(dir, "state.json")
	if err := os.WriteFile(state, []byte(`{"version":1,"repo":"demo/api","prs":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pollPRs(t.Context(), "demo/api", state, &strings.Builder{}, activityFeed(t, fixture)); err != nil {
		t.Fatal(err)
	}
	mergedSnapshot := strings.Replace(os.Getenv("PR_FIXTURE"), `"state":"OPEN"`, `"state":"MERGED"`, 1)
	t.Setenv("PR_FIXTURE", mergedSnapshot)
	now := time.Now().UTC().Add(-time.Second)
	job := PRJob{Number: 3, Action: "reconcile", Head: head, ObservedAt: now}
	job.ID = job.key("demo/api")
	prs := map[int]prSnapshot{3: {State: "MERGED", Head: head}}
	data, _ := json.Marshal(prCheckpoint{Version: 1, Repo: "demo/api", PRs: prs, Jobs: []PRJob{job}, LastChange: now})
	if err := os.WriteFile(state, data, 0o600); err != nil {
		t.Fatal(err)
	}
	o := PRDispatchOptions{Repo: "demo/api", State: state, DB: filepath.Join(dir, "ledger.db")}
	var buf strings.Builder
	if err := DispatchPRJobs(t.Context(), o, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"evidence"`) || !strings.Contains(buf.String(), `"state":"linear_profile_required"`) {
		t.Fatalf("unexpected reconcile output: %s", buf.String())
	}
	if !strings.Contains(buf.String(), `"issue":"VAL-123"`) {
		t.Fatalf("missing issue evidence: %s", buf.String())
	}
}
