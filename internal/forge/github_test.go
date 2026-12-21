package forge

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func fakeGitHub(t *testing.T, out string, err error) (*GitHub, *[][]string) {
	t.Helper()
	var calls [][]string
	g := &GitHub{
		LookPath: func(string) (string, error) { return "/bin/gh", nil },
		Exec: func(_ context.Context, _ string, _ string, args []string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			return out, err
		},
	}
	return g, &calls
}

func joinArgs(calls [][]string, i int) string {
	return strings.Join(calls[i], " ")
}

func TestGitHubCreate(t *testing.T) {
	g, calls := fakeGitHub(t, `{"number":12,"url":"https://x/pr/12","title":"T","state":"OPEN","headRefName":"temper/r1","baseRefName":"main","isDraft":true}`, nil)
	pr, err := g.Create(context.Background(), "/repo", CreateOptions{Title: "T", Body: "b", Base: "main", Head: "temper/r1", Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 12 || pr.State != "draft" || pr.Head != "temper/r1" || pr.Base != "main" {
		t.Fatalf("%+v", pr)
	}
	got := joinArgs(*calls, 0)
	for _, want := range []string{"pr create", "--title T", "--body b", "--base main", "--head temper/r1", "--draft"} {
		if !strings.Contains(got, want) {
			t.Fatalf("argv %q missing %q", got, want)
		}
	}
}

func TestGitHubCreateRequiresTitle(t *testing.T) {
	g, _ := fakeGitHub(t, "", nil)
	if _, err := g.Create(context.Background(), "/repo", CreateOptions{}); err == nil {
		t.Fatal("empty title must fail")
	}
}

func TestGitHubFind(t *testing.T) {
	g, calls := fakeGitHub(t, `[{"number":7,"url":"https://x/pr/7","title":"T","state":"OPEN","headRefName":"temper/r1","baseRefName":"main","isDraft":false}]`, nil)
	pr, found, err := g.Find(context.Background(), "/repo", "temper/r1")
	if err != nil || !found || pr.Number != 7 || pr.State != "open" {
		t.Fatalf("%+v %v %v", pr, found, err)
	}
	if got := joinArgs(*calls, 0); !strings.Contains(got, "pr list --head temper/r1") {
		t.Fatalf("argv %q", got)
	}
	empty, _ := fakeGitHub(t, `[]`, nil)
	if _, found, err := empty.Find(context.Background(), "/repo", "nope"); err != nil || found {
		t.Fatalf("empty list must report not-found: %v %v", found, err)
	}
}

func TestGitHubSyncIngestsChecks(t *testing.T) {
	out := `{"number":12,"url":"https://x/pr/12","title":"T","state":"OPEN","headRefName":"h","baseRefName":"main","isDraft":false,` +
		`"statusCheckRollup":[` +
		`{"name":"tests","status":"COMPLETED","conclusion":"SUCCESS","detailsUrl":"https://x/1"},` +
		`{"name":"lint","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://x/2"},` +
		`{"name":"build","status":"IN_PROGRESS","conclusion":"","detailsUrl":""}` +
		`]}`
	g, _ := fakeGitHub(t, out, nil)
	pr, err := g.Sync(context.Background(), "/repo", 12)
	if err != nil {
		t.Fatal(err)
	}
	if len(pr.Checks) != 3 {
		t.Fatalf("%+v", pr.Checks)
	}
	if pr.Checks[0].State != "passing" || pr.Checks[1].State != "failing" || pr.Checks[2].State != "pending" {
		t.Fatalf("%+v", pr.Checks)
	}
	if pr.Verdict() != "failing" {
		t.Fatalf("verdict %q", pr.Verdict())
	}
	if _, err := g.Sync(context.Background(), "/repo", 0); err == nil {
		t.Fatal("zero number must fail")
	}
}

func TestGitHubChecksFallsBackToRuns(t *testing.T) {
	calls := 0
	g := &GitHub{
		LookPath: func(string) (string, error) { return "/bin/gh", nil },
		Exec: func(_ context.Context, _ string, _ string, args []string) (string, error) {
			calls++
			if args[1] == "checks" {
				return "", fmt.Errorf("no pull requests found")
			}
			return `[{"name":"CI","status":"completed","conclusion":"success","url":"https://x/r/1"}]`, nil
		},
	}
	checks, err := g.Checks(context.Background(), "/repo", "abc1234")
	if err != nil || len(checks) != 1 || checks[0].State != "passing" {
		t.Fatalf("%+v %v", checks, err)
	}
	if calls != 2 {
		t.Fatalf("expected fallback call, got %d", calls)
	}
}

func TestGitHubChecksNoFallbackForBranch(t *testing.T) {
	g, _ := fakeGitHub(t, "", fmt.Errorf("no pull requests found"))
	if _, err := g.Checks(context.Background(), "/repo", "my-branch"); err == nil {
		t.Fatal("branch miss must surface the gh error")
	}
}

func TestGitHubMissingBinary(t *testing.T) {
	g := &GitHub{LookPath: func(string) (string, error) { return "", fmt.Errorf("missing") }}
	if _, err := g.Create(context.Background(), "/repo", CreateOptions{Title: "t"}); err == nil || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("%v", err)
	}
}

func TestPRVerdict(t *testing.T) {
	if (PR{State: "open"}).Verdict() != "clean" {
		t.Fatal("open without checks is clean")
	}
	if (PR{State: "merged"}).Verdict() != "merged" {
		t.Fatal("merged passes through")
	}
	p := PR{State: "open", Checks: []Check{{State: "passing"}, {State: "pending"}}}
	if p.Verdict() != "pending" {
		t.Fatalf("verdict %q", p.Verdict())
	}
}

func TestGitHubReadyConfirmsOpen(t *testing.T) {
	calls := 0
	g := &GitHub{
		LookPath: func(string) (string, error) { return "/bin/gh", nil },
		Exec: func(_ context.Context, _ string, _ string, args []string) (string, error) {
			calls++
			if args[1] == "ready" {
				return "", nil
			}
			return `{"number":7,"url":"https://x/pr/7","title":"T","state":"OPEN","headRefName":"h","baseRefName":"main","isDraft":false}`, nil
		},
	}
	pr, err := g.Ready(context.Background(), "/repo", 7)
	if err != nil || pr.State != "open" || pr.Draft {
		t.Fatalf("%+v %v", pr, err)
	}
	if calls != 2 {
		t.Fatalf("expected ready + read-back, got %d calls", calls)
	}
}

func TestGitHubCloseConfirmsClosed(t *testing.T) {
	g, calls := fakeGitHub(t, `{"number":7,"url":"https://x/pr/7","title":"T","state":"CLOSED","headRefName":"h","baseRefName":"main","isDraft":false}`, nil)
	pr, err := g.Close(context.Background(), "/repo", 7)
	if err != nil || pr.State != "closed" {
		t.Fatalf("%+v %v", pr, err)
	}
	if got := joinArgs(*calls, 0); !strings.HasPrefix(got, "pr close 7") {
		t.Fatalf("first call must close, got %q", got)
	}
	if len(*calls) != 2 {
		t.Fatalf("expected close + read-back, got %d calls", len(*calls))
	}
}

func TestGitHubMergeVerifiesHeadAndConfirms(t *testing.T) {
	var calls [][]string
	g := &GitHub{
		LookPath: func(string) (string, error) { return "/bin/gh", nil },
		Exec: func(_ context.Context, _ string, _ string, args []string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			if args[1] == "merge" {
				return "", nil
			}
			// First Sync is the open-guard, second is the merged read-back.
			state := "OPEN"
			for _, c := range calls {
				if c[1] == "merge" {
					state = "MERGED"
				}
			}
			return `{"number":7,"url":"https://x/pr/7","title":"T","state":"` + state + `","headRefName":"h","baseRefName":"main","isDraft":false}`, nil
		},
	}
	pr, err := g.Merge(context.Background(), "/repo", 7, "abc123def456", "squash")
	if err != nil || pr.State != "merged" {
		t.Fatalf("%+v %v", pr, err)
	}
	var sawMerge bool
	for _, c := range calls {
		joined := strings.Join(c, " ")
		if strings.HasPrefix(joined, "pr merge 7") {
			sawMerge = true
			for _, want := range []string{"--squash", "--match-head-commit", "abc123def456"} {
				if !strings.Contains(joined, want) {
					t.Fatalf("merge call missing %q: %q", want, joined)
				}
			}
		}
	}
	if !sawMerge {
		t.Fatal("no merge call issued")
	}
	// Sync runs before (guard) and after (read-back), so at least 3 calls.
	if len(calls) < 3 {
		t.Fatalf("expected pre-check + merge + read-back, got %d", len(calls))
	}
}

func TestGitHubMergeSurfacesRefusalsVerbatim(t *testing.T) {
	refusal := "pull request is not mergeable: the base branch policy prohibits merging"
	g, _ := fakeGitHub(t, "", fmt.Errorf("%s", refusal))
	_, err := g.Merge(context.Background(), "/repo", 7, "abc123", "merge")
	if err == nil || !strings.Contains(err.Error(), "not mergeable") {
		t.Fatalf("refusal must surface verbatim: %v", err)
	}
}

func TestGitHubMergeRejectsBadInputs(t *testing.T) {
	g, _ := fakeGitHub(t, "", nil)
	if _, err := g.Merge(context.Background(), "/repo", 0, "abc", "merge"); err == nil {
		t.Fatal("zero number must fail")
	}
	if _, err := g.Merge(context.Background(), "/repo", 7, "  ", "merge"); err == nil {
		t.Fatal("empty head must fail")
	}
	if _, err := g.Merge(context.Background(), "/repo", 7, "abc", "octopus"); err == nil {
		t.Fatal("unknown method must fail")
	}
}

func TestGitHubCommentsIngestsReviews(t *testing.T) {
	out := `{"comments":[{"author":{"login":"alice"},"body":"  looks good  ","path":"","line":0}],` +
		`"reviews":[{"author":{"login":"bob"},"body":"","comments":[` +
		`{"author":{"login":"bob"},"body":"nit: rename","path":"x.go","line":42}` +
		`]}]}`
	g, _ := fakeGitHub(t, out, nil)
	cs, err := g.Comments(context.Background(), "/repo", 7)
	if err != nil || len(cs) != 2 {
		t.Fatalf("%+v %v", cs, err)
	}
	if cs[0].Author != "alice" || cs[0].Body != "looks good" || cs[0].Line != 0 {
		t.Fatalf("%+v", cs[0])
	}
	if cs[1].Path != "x.go" || cs[1].Line != 42 || cs[1].Body != "nit: rename" {
		t.Fatalf("%+v", cs[1])
	}
}

func TestGitHubCommentRequiresBody(t *testing.T) {
	g, _ := fakeGitHub(t, "", nil)
	if err := g.Comment(context.Background(), "/repo", 7, "  "); err == nil {
		t.Fatal("empty body must fail")
	}
	if err := g.Comment(context.Background(), "/repo", 0, "hi"); err == nil {
		t.Fatal("zero number must fail")
	}
}

func TestGitHubReviewFlags(t *testing.T) {
	for _, tc := range []struct{ state, flag string }{
		{"approve", "--approve"},
		{"comment", "--comment"},
		{"request-changes", "--request-changes"},
	} {
		g, calls := fakeGitHub(t, "", nil)
		if err := g.Review(context.Background(), "/repo", 7, tc.state, "b"); err != nil {
			t.Fatal(err)
		}
		got := joinArgs(*calls, 0)
		if !strings.Contains(got, tc.flag) || !strings.Contains(got, "--body b") {
			t.Fatalf("review call %q missing flag/body", got)
		}
	}
	g, _ := fakeGitHub(t, "", nil)
	if err := g.Review(context.Background(), "/repo", 7, "ship", ""); err == nil {
		t.Fatal("unknown review state must fail")
	}
}
