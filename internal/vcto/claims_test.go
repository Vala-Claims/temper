package vcto

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func TestDispatchClaimsAndHeldSince(t *testing.T) {
	ctx := context.Background()
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	cfg := config.Defaults()
	scope := Enrollment{repos: []string{"demo/api"}, teams: []string{"t"}}
	_ = scope
	req := DispatchRequest{Repo: "Demo/API", Role: "build"}
	pool := []WorkerStatus{{ID: "cursor", Identity: "cursor", Agent: "cursor", Provider: "cursor",
		Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
		ObservedAt: time.Now().UTC().Add(-time.Second), ValidForSeconds: 300, Capacity: 1,
		Quotas: []QuotaWindow{{RemainingPercent: &[]int{50}[0], ResetsAt: time.Now().Add(time.Hour)}}}}
	now := time.Now().UTC()
	res, err := ledger.ReserveWorker(ctx, cfg, req, pool, "job-1", now, now.Add(time.Hour))
	if err != nil || !res.Acquired {
		t.Fatalf("reserve: %+v %v", res, err)
	}
	claims, err := ledger.DispatchClaims(ctx)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claims: %+v %v", claims, err)
	}
	c := claims[0]
	if c.Repo != "demo/api" || c.Role != "build" || c.Job != "job-1" || c.Worker != "cursor" || !c.Held {
		t.Fatalf("claim parse wrong: %+v", c)
	}
	if !c.HeldSinceKnown || c.HeldSince.IsZero() {
		t.Fatalf("held-since unknown for a fresh claim: %+v", c)
	}

	// Finish records the outcome; the claim stays for dedup, no longer held.
	if ok, err := ledger.FinishDispatch(ctx, req, "job-1", "cursor", string("completed")+":"+strings.Repeat("a", 12)); err != nil || !ok {
		t.Fatalf("finish: %v %v", ok, err)
	}
	claims, err = ledger.DispatchClaims(ctx)
	if err != nil || len(claims) != 1 || claims[0].Held || claims[0].Outcome == "" {
		t.Fatalf("finished claim: %+v %v", claims, err)
	}
}
