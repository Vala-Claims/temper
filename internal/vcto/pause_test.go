package vcto

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func pauseLedger(t *testing.T) *Ledger {
	t.Helper()
	ledger, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	return ledger
}

func TestPauseLifecycle(t *testing.T) {
	ctx := context.Background()
	ledger := pauseLedger(t)
	now := time.Now().UTC().Truncate(time.Second)

	fresh, err := ledger.ActivePauses(ctx, now)
	if err != nil || len(fresh) != 0 {
		t.Fatalf("fresh ledger: %+v %v", fresh, err)
	}

	set := &Pause{Scope: PauseScopeWorker, Target: "cursor", Until: now.Add(time.Hour), Reason: "deploy window"}
	stored, err := ledger.SetPause(ctx, set, now)
	if err != nil || !stored.Active(now) || stored.Describe() != "cursor is paused until "+set.Until.Format(time.RFC3339)+" (reason: deploy window)" {
		t.Fatalf("pause read-back: %+v %v", stored, err)
	}

	// Upsert: setting the same target with a farther until replaces it.
	extended := &Pause{Scope: PauseScopeWorker, Target: "cursor", Until: now.Add(2 * time.Hour), Reason: "deploy window extended"}
	if _, err := ledger.SetPause(ctx, extended, now); err != nil {
		t.Fatal(err)
	}
	pauses, err := ledger.ActivePauses(ctx, now)
	if err != nil || len(pauses) != 1 || !pauses[0].Until.Equal(extended.Until.UTC()) {
		t.Fatalf("upsert did not replace: %+v %v", pauses, err)
	}

	// Validation: future until, non-empty reason, valid targets, scope set.
	bad := []*Pause{
		{Scope: "galaxy", Target: "x", Until: now.Add(time.Hour), Reason: "r"},
		{Scope: PauseScopeWorker, Until: now.Add(time.Hour), Reason: "r"},
		{Scope: PauseScopeWorker, Target: "BAD ID!", Until: now.Add(time.Hour), Reason: "r"},
		{Scope: PauseScopeRepository, Target: "no-slash", Until: now.Add(time.Hour), Reason: "r"},
		{Scope: PauseScopeWorker, Target: "cursor", Reason: "r"},
		{Scope: PauseScopeWorker, Target: "cursor", Until: now.Add(-time.Hour), Reason: "r"},
		{Scope: PauseScopeWorker, Target: "cursor", Until: now.Add(time.Hour)},
	}
	for _, p := range bad {
		if err := ValidatePause(p); err == nil {
			t.Errorf("invalid pause accepted: %+v", p)
		}
	}

	// Factory normalizes its target.
	factory := &Pause{Scope: PauseScopeFactory, Until: now.Add(time.Hour), Reason: "hold the line"}
	if err := ValidatePause(factory); err != nil || factory.Target != FactoryPauseTarget {
		t.Fatalf("factory pause: %+v %v", factory, err)
	}

	// Expiry clears lazily on read.
	if _, err := ledger.SetPause(ctx, &Pause{Scope: PauseScopeWorker, Target: "codex", Until: now.Add(time.Second), Reason: "brief"}, now); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	pauses, err = ledger.ActivePauses(ctx, time.Now().UTC())
	if err != nil || len(pauses) != 1 || pauses[0].Target != "cursor" {
		t.Fatalf("expired pause not cleared: %+v %v", pauses, err)
	}

	// Lift verifies removal.
	removed, err := ledger.LiftPause(ctx, PauseScopeWorker, "cursor", time.Now())
	if err != nil || !removed {
		t.Fatalf("lift: %v %v", removed, err)
	}
	if removedAgain, err := ledger.LiftPause(ctx, PauseScopeWorker, "cursor", time.Now()); err != nil || removedAgain {
		t.Fatalf("double lift: %v %v", removedAgain, err)
	}
	pauses, err = ledger.ActivePauses(ctx, time.Now())
	if err != nil || len(pauses) != 0 {
		t.Fatalf("post-lift: %+v %v", pauses, err)
	}
}

func TestPauseBlocksDispatch(t *testing.T) {
	now := time.Now().UTC()
	pauses := []Pause{
		{Scope: PauseScopeWorker, Target: "cursor", Until: now.Add(time.Hour), Reason: "deploy window"},
	}
	if _, blocked := PauseBlocksDispatch(pauses, "demo/api", "cursor", now); !blocked {
		t.Fatal("paused worker not blocked")
	}
	if _, blocked := PauseBlocksDispatch(pauses, "demo/api", "codex", now); blocked {
		t.Fatal("unpaused worker blocked")
	}
	repo := []Pause{{Scope: PauseScopeRepository, Target: "demo/api", Until: now.Add(time.Hour), Reason: "freeze"}}
	if _, blocked := PauseBlocksDispatch(repo, "demo/api", "any", now); !blocked {
		t.Fatal("paused repository not blocked")
	}
	factory := []Pause{{Scope: PauseScopeFactory, Until: now.Add(time.Hour), Reason: "hold"}}
	if _, blocked := PauseBlocksDispatch(factory, "demo/api", "cursor", now); !blocked {
		t.Fatal("factory pause not blocking")
	}

	// Gated selection renders the pause verbatim in the checks.
	cfg := config.Defaults()
	workers := []WorkerStatus{{
		ID: "cursor", Identity: "cursor", Agent: "cursor", Provider: "cursor",
		Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
		ObservedAt: now, ValidForSeconds: 300, Capacity: 1,
		Quotas: []QuotaWindow{{RemainingPercent: &[]int{50}[0], ResetsAt: now.Add(time.Hour)}},
	}}
	nowArg := time.Now().UTC().Add(-time.Second)
	workers[0].ObservedAt = nowArg
	decision, err := SelectWorkerGated(cfg, DispatchRequest{Repo: "demo/api", Role: "build"}, workers, nowArg, pauses)
	if err != nil || decision.State != "queued" || len(decision.Checks) != 1 {
		t.Fatalf("gated selection: %+v %v", decision, err)
	}
	if !strings.Contains(decision.Checks[0].Reason, "paused until") || !strings.Contains(decision.Checks[0].Reason, "deploy window") {
		t.Fatalf("refusal does not name the pause: %q", decision.Checks[0].Reason)
	}
	// Without pauses the same pool is selectable.
	if plain, err := SelectWorker(cfg, DispatchRequest{Repo: "demo/api", Role: "build"}, workers, nowArg); err != nil || plain.State != "selected" {
		t.Fatalf("ungated selection broke: %+v %v", plain, err)
	}
}

// TestLaunchRefusedWhilePaused proves the hard gate: an explicit launch on a
// paused worker errors pre-reservation, and lifting it lets the same job
// through.
func TestLaunchRefusedWhilePaused(t *testing.T) {
	if testing.Short() {
		t.Skip("launch fixture")
	}
	fx := newForegroundLaunchFixture(t, "cursor", "cursor", "cursor", "cursor-agent", "composer-2.5")
	job := "paused-launch"
	_, err := fx.Ledger.SetPause(context.Background(), &Pause{Scope: PauseScopeWorker, Target: "cursor", Until: time.Now().Add(time.Hour), Reason: "deploy window"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	refused, err := fx.launch(job, fx.model, false)
	if err == nil {
		t.Fatalf("paused worker launched: %+v", refused)
	}
	if !strings.Contains(err.Error(), "launch refused") || !strings.Contains(err.Error(), "deploy window") {
		t.Fatalf("refusal does not name the pause: %v", err)
	}
	if refused.RunID != "" || refused.Decision.State != "" {
		t.Fatalf("refused launch reserved a worker: %+v", refused)
	}
	if _, err := fx.Ledger.LiftPause(context.Background(), PauseScopeWorker, "cursor", time.Now()); err != nil {
		t.Fatal(err)
	}
	fx.writeShim("turn.completed")
	completed, err := fx.launch(job, fx.model, false)
	if err != nil || completed.State != "completed" || completed.RunID == "" {
		t.Fatalf("lifted pause still refused: %+v %v", completed, err)
	}
}
