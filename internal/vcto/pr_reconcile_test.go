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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMergeBranchIssue(t *testing.T) {
	for branch, want := range map[string]string{
		"codex/dev-793-sandbox-webhook":         "DEV-793",
		"dev/dev-817-remediate":                 "DEV-817",
		"fix-without-issue":                     "",
		"val-123-val-456":                       "",
		"VAL-123":                               "VAL-123",
		"james/val-5787-signed-nov-2026-stamps": "VAL-5787",
		"val-123-nov-2026-fix":                  "VAL-123",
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

// mutableCloseCaller is a Linear fake whose issue status flips to Done when
// save_issue targets the Done state, mirroring the real read-back contract.
type mutableCloseCaller struct {
	status, statusType string
	revision           time.Time
	saves              int
	comments           []string
}

func (m *mutableCloseCaller) caller() linearToolCaller {
	return toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		result := func(body string) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: body}}}, nil
		}
		switch p.Name {
		case "get_issue":
			body, _ := json.Marshal(map[string]any{
				"id": "VAL-42", "uuid": "00000000-0000-4000-8000-000000000042", "teamId": "team-1",
				"status": m.status, "statusType": m.statusType, "assigneeId": "owner-1", "updatedAt": m.revision,
			})
			return result(string(body))
		case "list_issue_statuses":
			return result(`[{"id":"done-id","type":"completed","name":"Done"},{"id":"review-id","type":"started","name":"In Review"}]`)
		case "save_comment":
			args := p.Arguments.(map[string]any)
			m.comments = append(m.comments, fmt.Sprint(args["body"]))
			return result(`{"ok":true}`)
		case "list_comments":
			items := []map[string]any{}
			for i, c := range m.comments {
				items = append(items, map[string]any{"id": fmt.Sprintf("c%d", i+1), "body": c})
			}
			body, _ := json.Marshal(map[string]any{"comments": items})
			return result(string(body))
		case "save_issue":
			m.saves++
			if args := p.Arguments.(map[string]any); args["state"] == "done-id" {
				m.status, m.statusType = "Done", "completed"
			}
			return result(`{"ok":true}`)
		}
		return nil, fmt.Errorf("unexpected tool: %s", p.Name)
	})
}

func TestCloseMergedIssueNotFound(t *testing.T) {
	// A branch naming an issue from another Linear workspace: get_issue
	// rejects with not-found. That is terminal for the job, not an error
	// that fails every dispatch pass.
	caller := toolCall(func(_ context.Context, _ *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{
			&mcp.TextContent{Text: `{"error":"invalid_request","message":"Could not find referenced Issue."}`}}}, nil
	})
	ledger, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	ev := prMergeEvidence{Number: 4428, Merged: true, MergeSHA: strings.Repeat("a", 40)}
	state, _, err := closeMergedIssue(context.Background(), caller, ledger, "demo/api", ev, "VA-4787")
	if err != nil || state != "no_unique_branch_issue" {
		t.Fatalf("not-found close: state=%q err=%v", state, err)
	}
}

func TestCloseMergedIssue(t *testing.T) {
	ev := prMergeEvidence{Number: 7, MergeSHA: strings.Repeat("e", 40), MergedAt: "2026-12-20T00:00:00Z",
		MergedBy: "kyle", ReviewDecision: "APPROVED", Checks: []string{"ci: SUCCESS"}}

	openLedger := func(t *testing.T) *Ledger {
		t.Helper()
		l, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "ledger.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	revision := time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)

	t.Run("closes an In Review issue after verified merge", func(t *testing.T) {
		fake := &mutableCloseCaller{status: "In Review", statusType: "started", revision: revision}
		state, reason, err := closeMergedIssue(context.Background(), fake.caller(), openLedger(t), "demo/api", ev, "VAL-42")
		if err != nil || state != "closed" {
			t.Fatalf("state=%q reason=%q err=%v", state, reason, err)
		}
		if fake.saves != 1 || len(fake.comments) != 1 || !strings.Contains(fake.comments[0], "Closure record: temper-closure:") {
			t.Fatalf("saves=%d comments=%v", fake.saves, fake.comments)
		}
	})

	t.Run("refuses issues that never handed off", func(t *testing.T) {
		fake := &mutableCloseCaller{status: "In Progress", statusType: "started", revision: revision}
		state, _, err := closeMergedIssue(context.Background(), fake.caller(), openLedger(t), "demo/api", ev, "VAL-42")
		if err != nil || state != "needs_acceptance" {
			t.Fatalf("state=%q err=%v", state, err)
		}
		if fake.saves != 0 || len(fake.comments) != 0 {
			t.Fatalf("no Linear write may happen before handoff: saves=%d comments=%v", fake.saves, fake.comments)
		}
	})

	t.Run("already completed is a no-op", func(t *testing.T) {
		fake := &mutableCloseCaller{status: "Done", statusType: "completed", revision: revision}
		state, _, err := closeMergedIssue(context.Background(), fake.caller(), openLedger(t), "demo/api", ev, "VAL-42")
		if err != nil || state != "already_completed" || fake.saves != 0 {
			t.Fatalf("state=%q err=%v saves=%d", state, err, fake.saves)
		}
	})

}
