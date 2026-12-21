package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type scheduleFixture struct {
	prs     []schedulePRHeader
	authors map[int]string
	reviews map[int][]githubReview
	checks  []requiredCheck
	decide  func(int) string
}

func (f scheduleFixture) runner() func(context.Context, ...string) ([]byte, error) {
	return func(_ context.Context, args ...string) ([]byte, error) {
		if slices.Contains(args, "list") {
			return json.Marshal(f.prs)
		}
		if slices.Contains(args, "view") {
			n := argPRNumber(args, "view")
			header, ok := headerByNumber(f.prs, n)
			if !ok {
				return nil, fmt.Errorf("unknown PR %d", n)
			}
			p := reviewPR{Number: header.Number, HeadRefOid: header.HeadRefOid, BaseRefName: header.BaseRefName, State: header.State, MergeStateStatus: "CLEAN", Mergeable: "MERGEABLE", ReviewDecision: f.decide(n), IsDraft: header.IsDraft}
			p.Author.Login = f.authors[n]
			return json.Marshal(p)
		}
		if len(args) > 0 && args[0] == "api" {
			n := argPullsNumber(args)
			page := f.reviews[n]
			if page == nil {
				page = []githubReview{}
			}
			return json.Marshal([][]githubReview{page})
		}
		if slices.Contains(args, "checks") {
			return json.Marshal(f.checks)
		}
		return nil, fmt.Errorf("unexpected gh invocation: %v", args)
	}
}

func TestSchedulePreview(t *testing.T) {
	ready := strings.Repeat("a", 40)
	needs := strings.Repeat("b", 40)
	draft := strings.Repeat("c", 40)
	blocked := strings.Repeat("d", 40)
	fx := scheduleFixture{
		prs: []schedulePRHeader{
			{Number: 10, HeadRefOid: ready, BaseRefName: "main", State: "OPEN"},
			{Number: 11, HeadRefOid: needs, BaseRefName: "main", State: "OPEN"},
			{Number: 12, HeadRefOid: draft, BaseRefName: "main", State: "OPEN", IsDraft: true},
			{Number: 13, HeadRefOid: blocked, BaseRefName: "main", State: "OPEN"},
		},
		authors: map[int]string{10: "author-ready", 11: "author-needs", 13: "author-blocked"},
		reviews: map[int][]githubReview{
			10: {{ID: 1, State: "APPROVED", Commit: ready, Association: "MEMBER", Submitted: time.Unix(10, 0), User: struct{ Login, Type string }{Login: "reviewer", Type: "User"}}},
			13: {{ID: 2, State: "CHANGES_REQUESTED", Commit: blocked, Association: "MEMBER", Submitted: time.Unix(20, 0), User: struct{ Login, Type string }{Login: "picky", Type: "User"}}},
		},
		checks: []requiredCheck{{Name: "Test", Bucket: "pass", State: "SUCCESS"}},
		decide: func(n int) string {
			switch n {
			case 11:
				return "REVIEW_REQUIRED"
			case 13:
				return "CHANGES_REQUESTED"
			default:
				return "APPROVED"
			}
		},
	}
	report, err := scheduleReviews(context.Background(), ScheduleOptions{Repo: "demo/api"}, time.Now(), fx.runner(), nil, nil)
	if err != nil {
		t.Fatalf("scheduleReviews: %v", err)
	}
	if report.Mode != "preview" || report.Repo != "demo/api" || len(report.PRs) != 4 {
		t.Fatalf("unexpected report: %+v", report)
	}
	byNum := map[int]SchedulePRReport{}
	for _, pr := range report.PRs {
		byNum[pr.Number] = pr
	}
	if got := byNum[10]; got.Action != "merge" || got.State != "would_merge" {
		t.Fatalf("PR 10 should preview a merge: %+v", got)
	}
	if got := byNum[11]; got.Action != "notify" || got.State != "would_notify" {
		t.Fatalf("PR 11 should preview a notify: %+v", got)
	}
	if got := byNum[12]; got.Action != "skipped" || got.State != "not_open_for_review" {
		t.Fatalf("PR 12 draft should be skipped: %+v", got)
	}
	if got := byNum[13]; got.Action != "skipped" || got.State != "blocked" || len(got.Blockers) == 0 {
		t.Fatalf("PR 13 should be blocked with reasons: %+v", got)
	}
}

func TestScheduleApplyValidatesInputs(t *testing.T) {
	run := func(_ context.Context, _ ...string) ([]byte, error) { return []byte(`[]`), nil }
	for _, tc := range []struct {
		name    string
		opts    ScheduleOptions
		errHint string
	}{
		{"missing channel", ScheduleOptions{Repo: "demo/api", Apply: true, Reviewer: "U12345678", SlackToken: "xoxb-fixture"}, "Slack IDs"},
		{"missing reviewer", ScheduleOptions{Repo: "demo/api", Apply: true, Channel: "C12345678", SlackToken: "xoxb-fixture"}, "Slack IDs"},
		{"missing token", ScheduleOptions{Repo: "demo/api", Apply: true, Channel: "C12345678", Reviewer: "U12345678"}, "SLACK_BOT_TOKEN"},
		{"negative escalation", ScheduleOptions{Repo: "demo/api", Apply: true, Channel: "C12345678", Reviewer: "U12345678", SlackToken: "xoxb-fixture", EscalateAfter: -1}, "escalate-after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := scheduleReviews(context.Background(), tc.opts, time.Now(), run, &Ledger{}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.errHint) {
				t.Fatalf("expected %q, got %v", tc.errHint, err)
			}
		})
	}
	t.Run("missing ledger", func(t *testing.T) {
		_, err := scheduleReviews(context.Background(), ScheduleOptions{Repo: "demo/api", Apply: true, Channel: "C12345678", Reviewer: "U12345678", SlackToken: "xoxb-fixture"}, time.Now(), run, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "ledger") {
			t.Fatalf("expected ledger error, got %v", err)
		}
	})
}

func TestScheduleApplyMergeAuthorization(t *testing.T) {
	head := strings.Repeat("a", 40)
	fx := scheduleFixture{
		prs:     []schedulePRHeader{{Number: 7, HeadRefOid: head, BaseRefName: "main", State: "OPEN"}},
		authors: map[int]string{7: "author"},
		reviews: map[int][]githubReview{
			7: {{ID: 1, State: "APPROVED", Commit: head, Association: "MEMBER", Submitted: time.Unix(10, 0), User: struct{ Login, Type string }{Login: "reviewer", Type: "User"}}},
		},
		checks: []requiredCheck{{Name: "Test", Bucket: "pass", State: "SUCCESS"}},
		decide: func(int) string { return "APPROVED" },
	}
	ledger, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "schedule.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	report, err := scheduleReviews(context.Background(), ScheduleOptions{Repo: "demo/api", Apply: true, Channel: "C12345678", Reviewer: "U12345678", SlackToken: "xoxb-fixture"}, time.Now(), fx.runner(), ledger, func(string) reviewPoster {
		return func(_ context.Context, _, _, _ string) (slackReceipt, error) {
			return slackReceipt{}, fmt.Errorf("should not post when a merge is pending")
		}
	})
	if err != nil {
		t.Fatalf("scheduleReviews: %v", err)
	}
	if len(report.PRs) != 1 || report.PRs[0].Action != "merge" || report.PRs[0].State != "merge_not_authorized" {
		t.Fatalf("ready PR without --merge-authorized should report merge_not_authorized, got %+v", report.PRs)
	}
}

func headerByNumber(prs []schedulePRHeader, n int) (schedulePRHeader, bool) {
	for _, p := range prs {
		if p.Number == n {
			return p, true
		}
	}
	return schedulePRHeader{}, false
}

func argPRNumber(args []string, after string) int {
	for i, a := range args {
		if a == after && i+1 < len(args) {
			n, _ := strconv.Atoi(args[i+1])
			return n
		}
	}
	return 0
}

func argPullsNumber(args []string) int {
	for _, a := range args {
		if idx := strings.Index(a, "/pulls/"); idx >= 0 {
			rest := a[idx+len("/pulls/"):]
			end := strings.IndexAny(rest, "/?")
			if end >= 0 {
				rest = rest[:end]
			}
			n, _ := strconv.Atoi(rest)
			return n
		}
	}
	return 0
}
