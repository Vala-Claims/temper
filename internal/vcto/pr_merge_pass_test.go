package vcto

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestClaimMergeLockRecoversOnlyExpiredUnfinishedClaims(t *testing.T) {
	ctx := context.Background()
	l, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	scope, err := Enroll([]string{"demo/api"}, []string{"pr-merge"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()

	if ok, err := l.claimMergeLock(ctx, scope, "first", now, now.Add(time.Minute)); !ok || err != nil {
		t.Fatalf("initial claim: %v %v", ok, err)
	}
	if ok, err := l.claimMergeLock(ctx, scope, "intruder", now.Add(time.Second), now.Add(2*time.Minute)); ok || err != nil {
		t.Fatalf("live lock was stolen: %v %v", ok, err)
	}
	if ok, err := l.claimMergeLock(ctx, scope, "recovery", now.Add(2*time.Minute), now.Add(3*time.Minute)); !ok || err != nil {
		t.Fatalf("expired lock was not reclaimed: %v %v", ok, err)
	}
	var owner string
	var outcome string
	var outcomeNS int64
	if err := l.db.QueryRowContext(ctx, `SELECT owner,outcome,outcome_ns FROM action_journal WHERE scope=? AND action_key=?`, scope.key(), mergeLockKey).Scan(&owner, &outcome, &outcomeNS); err != nil {
		t.Fatal(err)
	}
	if owner != "recovery" || outcome != "" || outcomeNS != 0 {
		t.Fatalf("unexpected recovered row: owner=%s outcome=%q outcome_ns=%d", owner, outcome, outcomeNS)
	}

	// A completed receipt remains durable; it is not an expired mutex lease.
	if ok, err := l.FinishAction(ctx, scope, mergeLockKey, "recovery", "verified"); !ok || err != nil {
		t.Fatalf("finish merge lock: %v %v", ok, err)
	}
	if ok, err := l.claimMergeLock(ctx, scope, "late", now.Add(4*time.Minute), now.Add(5*time.Minute)); ok || err != nil {
		t.Fatalf("completed claim was reissued: %v %v", ok, err)
	}
}

func TestClaimMergeLockCompetingRecovery(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "ledger.db")
	a, err := OpenLedger(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenLedger(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	scope, err := Enroll([]string{"demo/api"}, []string{"pr-merge"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if ok, err := a.claimMergeLock(ctx, scope, "expired", now.Add(-2*time.Minute), now.Add(-time.Minute)); !ok || err != nil {
		t.Fatalf("seed expired lock: %v %v", ok, err)
	}

	var wg sync.WaitGroup
	winners := make(chan string, 2)
	for owner, ledger := range map[string]*Ledger{"one": a, "two": b} {
		wg.Go(func() {
			ok, err := ledger.claimMergeLock(ctx, scope, owner, now, now.Add(time.Minute))
			if err != nil {
				t.Error(err)
			}
			if ok {
				winners <- owner
			}
		})
	}
	wg.Wait()
	close(winners)
	if len(winners) != 1 {
		t.Fatalf("expected one recovery winner, got %d", len(winners))
	}
	owner := <-winners
	var count int
	if err := a.db.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE scope=? AND action_key=? AND owner=?`, scope.key(), mergeLockKey, owner).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("winning owner %q has %d rows", owner, count)
	}
}

func TestMergeLockExpiryDoesNotReissuePerPRClaim(t *testing.T) {
	ctx := context.Background()
	l, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	scope, err := Enroll([]string{"demo/api"}, []string{"pr-merge"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	key := fmt.Sprintf("merge:demo/api#%d", 42)
	if ok, err := l.ClaimAction(ctx, scope, key, "controller", now.Add(-time.Minute)); !ok || err != nil {
		t.Fatalf("seed per-PR claim: %v %v", ok, err)
	}
	if ok, err := l.ClaimAction(ctx, scope, key, "retry", now.Add(time.Minute)); ok || err != nil {
		t.Fatalf("expired per-PR merge claim was reissued: %v %v", ok, err)
	}
}
