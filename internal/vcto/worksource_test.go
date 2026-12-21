package vcto

import (
	"context"
	"testing"
	"time"
)

func TestWorkSourceAdapters(t *testing.T) {
	// GitHubPR satisfies PRSource; LinearIssues satisfies IssueSource. The
	// split is the contract: each implements exactly its own surface.
	var pr PRSource = GitHubPR{}
	var is IssueSource = &LinearIssues{
		read: func(_ context.Context, team string) ([]ObservedIssue, error) {
			return []ObservedIssue{{ID: "x", Team: team, UpdatedAt: time.Now()}}, nil
		},
		closer: func() error { return nil },
	}
	issues, err := is.ListIssues(context.Background(), "team-1")
	if err != nil || len(issues) != 1 || issues[0].Team != "team-1" {
		t.Fatalf("issue source: %+v %v", issues, err)
	}
	if err := is.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// A nil closer still closes cleanly.
	if err := (&LinearIssues{read: func(context.Context, string) ([]ObservedIssue, error) { return nil, nil }}).Close(); err != nil {
		t.Fatalf("nil closer: %v", err)
	}
	_ = pr
}
