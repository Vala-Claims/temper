package vcto

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGatherAskFactsRecentMerges(t *testing.T) {
	ctx := context.Background()
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	scope, err := Enroll([]string{"demo/api"}, []string{"team-id"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)
	if _, err := ledger.db.ExecContext(ctx, `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns,outcome_ns) VALUES (?,?,?,?,?,?,?)`,
		scope.key(), "merge:demo/api#7", "worker", 0, "abc123", now.UnixNano(), now.UnixNano()); err != nil {
		t.Fatal(err)
	}
	facts, _, err := GatherAskFacts(ctx, ledger, scope, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.RecentMerges) != 1 || facts.RecentMerges[0].Repo != "demo/api" || facts.RecentMerges[0].PR != 7 || facts.RecentMerges[0].MergeCommit != "abc123" {
		t.Fatalf("recent merges: %+v", facts.RecentMerges)
	}
	prompt := ComposeAskPrompt("what merged?", facts, nil, nil)
	if !strings.Contains(prompt, "recent merge: demo/api#7") {
		t.Fatalf("prompt missing merge fact:\n%s", prompt)
	}
}
