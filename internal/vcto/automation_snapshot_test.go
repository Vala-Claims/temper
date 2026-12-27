package vcto

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadAutomationSnapshot(t *testing.T) {
	ctx := context.Background()
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	scope, err := Enroll([]string{"demo/api"}, []string{"team-1"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	sha := strings.Repeat("e", 40)
	// The merge gate journals receipts under its own enrollment (repo +
	// "pr-merge"), not the caller's team enrollment. Write through the real
	// producer APIs under that scope; the read below uses the team
	// enrollment and must still find the merge.
	gateScope, err := Enroll([]string{"demo/api"}, []string{"pr-merge"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.ClaimAction(ctx, gateScope, "merge:demo/api#7", "controller", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ok, err := ledger.FinishAction(ctx, gateScope, "merge:demo/api#7", "controller", sha); err != nil || !ok {
		t.Fatalf("finish merge receipt: ok=%v err=%v", ok, err)
	}
	// An unrelated journaled action and an unfinished merge claim are excluded.
	if _, err := ledger.db.ExecContext(ctx, `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns,outcome_ns) VALUES (?,?,?,?,?,?,?)`,
		scope.key(), "handoff:abc:7", "controller", int64(0), "linked", now.UnixNano(), now.UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.ClaimAction(ctx, gateScope, "merge:demo/api#9", "controller", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	claims := []DispatchClaim{
		{Worker: "spark-omp", Held: true, HeldSince: now.Add(-10 * time.Minute), HeldSinceKnown: true},
		{Worker: "spark-omp", Held: true},
		{Worker: "spark-codex", Held: false},
	}
	got, err := LoadAutomationSnapshot(ctx, ledger, scope, claims, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Merges) != 1 || got.Merges[0].Repo != "demo/api" || got.Merges[0].PR != 7 || got.Merges[0].MergeCommit != sha || got.Merges[0].At.IsZero() {
		t.Fatalf("merges = %+v", got.Merges)
	}
	if len(got.HeldClaims) != 1 || got.HeldClaims[0].Worker != "spark-omp" || got.HeldClaims[0].Held != 2 || got.HeldClaims[0].OldestAgeSecs != 600 {
		t.Fatalf("held claims = %+v", got.HeldClaims)
	}
	if len(got.Pauses) != 0 {
		t.Fatalf("pauses = %+v", got.Pauses)
	}
}
