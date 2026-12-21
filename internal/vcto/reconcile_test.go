package vcto

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestReconcileKeepsLastCompleteObservation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "factory.db")
	store, err := OpenLedger(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := Enroll([]string{"Demo/API", "demo/web"}, []string{"team-id"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	unavailable := false
	repos := func(_ context.Context, repo string) ([]ObservedPR, error) {
		if unavailable && repo == "demo/web" {
			return nil, errors.New("page 2 failed")
		}
		return []ObservedPR{{PullRequest: PullRequest{Repo: repo, Number: 17, Title: "Example", State: "open"}, Head: "abc", Branch: "james/demo-42-work"}}, nil
	}
	teams := func(_ context.Context, team string) ([]ObservedIssue, error) {
		return []ObservedIssue{{ID: "stable-id", Identifier: "DEMO-42", Title: "Example", State: "done", UpdatedAt: now, CompletedAt: now, Team: team}}, nil
	}
	result, err := Reconcile(ctx, store, scope, now, repos, teams)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.OpenPRs) != 2 || len(result.Links) != 2 || result.CompletedLast24h != 1 {
		t.Fatalf("unexpected observation: %+v", result)
	}
	// The history fact mirrors the live counts exactly. The fixture issues
	// carry no creation timestamp, so new-24h is honestly unknown (nil),
	// never a quiet zero.
	fact := result.Fact()
	if fact.OpenPRs != 2 || fact.Completed24h != 1 || fact.BacklogTotal != 0 || fact.New24h != nil || len(fact.NewIDs) != 0 {
		t.Fatalf("unexpected history fact: %+v", fact)
	}
	if len(fact.OpenPRsByRepo) != 2 || fact.OpenPRsByRepo["demo/api"] != 1 || fact.OpenPRsByRepo["demo/web"] != 1 {
		t.Fatalf("per-repo breakdown wrong: %+v", fact.OpenPRsByRepo)
	}
	// The new-24h count counts creation timestamps when they exist.
	at := now.Add(-30 * time.Minute)
	openIssue := []ObservedIssue{{ID: "stable-id", Identifier: "DEMO-42", Title: "Example", State: "in_review", CreatedAt: at, UpdatedAt: now, Team: "team-id", PriorityName: "High", Labels: []IssueAnchor{{Name: "bug"}}}}
	openView, openFact, viewErr := observation{Sources: Sources{GitHubObservedAt: now, LinearObservedAt: now}, Issues: openIssue}.view(now, false)
	if viewErr != nil {
		t.Fatal(viewErr)
	}
	if openFact.New24h == nil || *openFact.New24h != 1 || len(openFact.NewIDs) != 1 || openFact.BacklogTotal != 1 || openFact.InReview != 1 || len(openView.InReview) != 1 || openView.InReview[0].PriorityName != "High" || len(openView.InReview[0].Labels) != 1 {
		t.Fatalf("new-24h fact wrong: %+v %+v", openFact, openView.InReview)
	}
	unavailable = true
	if _, err := Reconcile(ctx, store, scope, now.Add(time.Minute), repos, teams); err == nil {
		t.Fatal("partial read reported success")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenLedger(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cached, err := store.Cached(ctx, scope, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !cached.Cached || !cached.Sources.GitHubObservedAt.Equal(now) || len(cached.OpenPRs) != 2 {
		t.Fatalf("partial read overwrote cache: %+v", cached)
	}
	emptyRepos := func(context.Context, string) ([]ObservedPR, error) { return nil, nil }
	emptyTeams := func(context.Context, string) ([]ObservedIssue, error) { return nil, nil }
	if _, err := Reconcile(ctx, store, scope, now.Add(-time.Minute), emptyRepos, emptyTeams); err != nil {
		t.Fatalf("older scan should be a benign no-op: %v", err)
	}
	if stale, err := store.Cached(ctx, scope, now.Add(time.Hour)); err != nil || !stale.Cached || len(stale.OpenPRs) != 2 {
		t.Fatalf("older scan must not replace newer data: %+v %v", stale, err)
	}
	next, err := Reconcile(ctx, store, scope, now.Add(2*time.Minute), emptyRepos, emptyTeams)
	if err != nil || len(next.OpenPRs) != 0 || next.CompletedLast24h != 0 {
		t.Fatalf("complete scan did not reconcile removed items: %+v %v", next, err)
	}
}
