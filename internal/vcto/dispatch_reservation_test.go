package vcto

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func TestReserveWorkerConcurrentAndDurable(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	cfg := config.Defaults()
	path := filepath.Join(t.TempDir(), "dispatch.db")
	a, err := OpenLedger(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenLedger(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	q := 90
	pool := []WorkerStatus{{ID: "worker", Identity: "builder", Agent: "codex", Provider: "openai", Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready", ObservedAt: now, ValidForSeconds: 600, Capacity: 1, Quotas: []QuotaWindow{{RemainingPercent: &q, ResetsAt: now.Add(time.Hour)}}}}
	req := DispatchRequest{Repo: "demo/api", Role: "build"}
	var wg sync.WaitGroup
	var winners atomic.Int32
	for _, l := range []*Ledger{a, b} {
		wg.Go(func() {
			r, err := l.ReserveWorker(ctx, cfg, req, pool, "job", now, now.Add(time.Minute))
			if err != nil {
				t.Error(err)
				return
			}
			if !r.Acquired && r.Decision.State != "already_reserved" {
				t.Errorf("unexpected replay %+v", r)
			}
			if r.Acquired {
				winners.Add(1)
			}
		})
	}
	wg.Wait()
	if got := winners.Load(); got != 1 {
		t.Fatalf("expected one durable claim, got %d", got)
	}
	// The new job must remain queued even after the old lease's deadline.
	c, err := OpenLedger(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	later := now.Add(2 * time.Minute)
	r, err := c.ReserveWorker(ctx, cfg, req, pool, "next", later, later.Add(time.Minute))
	if err != nil || r.Acquired || r.Decision.State != "queued" {
		t.Fatalf("unexpected capacity: %+v %v", r, err)
	}
	if ok, err := a.FinishDispatch(ctx, req, "job", "worker", "verified"); !ok || err != nil {
		t.Fatalf("finish: %v %v", ok, err)
	}
	r, err = c.ReserveWorker(ctx, cfg, req, pool, "job", later, later.Add(time.Minute))
	if err != nil || r.Acquired || r.Decision.State != "already_reserved" {
		t.Fatalf("completed replay: %+v %v", r, err)
	}
	r, err = c.ReserveWorker(ctx, cfg, req, pool, "next", later, later.Add(time.Minute))
	if err != nil || !r.Acquired {
		t.Fatalf("capacity not released: %+v %v", r, err)
	}
}
