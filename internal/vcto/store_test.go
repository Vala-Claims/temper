package vcto

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestActionClaimSurvivesRestart(t *testing.T) {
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
	scope, err := Enroll([]string{"demo/api"}, []string{"team"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	winners := make(chan string, 2)
	for owner, ledger := range map[string]*Ledger{"one": a, "two": b} {
		wg.Go(func() {
			ok, err := ledger.ClaimAction(ctx, scope, "example", owner, time.Now().Add(-time.Minute))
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
		t.Fatalf("expected one owner, got %d", len(winners))
	}
	owner := <-winners
	fresh, err := OpenLedger(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if ok, err := fresh.ClaimAction(ctx, scope, "example", "new", time.Now().Add(time.Hour)); ok || err != nil {
		t.Fatalf("expired action reissued: %v %v", ok, err)
	}
	if ok, err := fresh.FinishAction(ctx, scope, "example", "new", "verified"); ok || err != nil {
		t.Fatalf("wrong owner finished action: %v %v", ok, err)
	}
	if ok, err := fresh.FinishAction(ctx, scope, "example", owner, "verified"); !ok || err != nil {
		t.Fatalf("owner failed to finish action: %v %v", ok, err)
	}
	if ok, err := fresh.FinishAction(ctx, scope, "example", owner, "changed"); ok || err != nil {
		t.Fatalf("overwrote outcome: %v %v", ok, err)
	}
}
