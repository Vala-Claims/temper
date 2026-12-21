package vcto

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func fptr(v float64) *float64 { return &v }
func bptr(v bool) *bool       { return &v }

func operationsFixture(now time.Time) OperationsInput {
	repo := "Demo/API"
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	watch := []OperationWatchJob{
		{ID: "pr-a", Repo: repo, Action: "review", PR: 10, ObservedAt: now.Add(-10 * time.Minute)},
		{ID: "pr-b", Repo: repo, Action: "incremental", PR: 11, ObservedAt: now.Add(-3 * time.Minute)},
		{ID: "pr-c", Repo: repo, Action: "review", PR: 12, ObservedAt: now.Add(-time.Minute)},
		// A repeated poll/read of the same job must not inflate the queue.
		{ID: "pr-a", Repo: repo, Action: "review", PR: 10, ObservedAt: now.Add(-10 * time.Minute)},
	}
	claims := []DispatchClaim{
		{Repo: repo, Role: "review", Job: "pr-c", Worker: "w1", Held: true, HeldSince: now.Add(-5 * time.Minute)},
		{Repo: repo, Role: "review", Job: "pr-e", Worker: "w2", Held: true, HeldSince: now.Add(-2 * time.Minute)},
		{Repo: repo, Role: "review", Job: "pr-f", Worker: "w1", Held: false, Outcome: "completed:run-old", HeldSince: now.Add(-30 * time.Minute)},
	}
	reviewGoal := func(pr int) string {
		return "PR " + repo + "#" + strconv.Itoa(pr) + ". Head " + head + ", base " + head + ", previous head . Review the full PR diff against the merge base."
	}
	incrementalGoal := func(pr int) string {
		return "PR " + repo + "#" + strconv.Itoa(pr) + ". Head " + head + ", base " + head + ", previous head . Review only the delta from the previous head."
	}
	conflictGoal := "PR " + repo + "#13. Head " + head + ". This pull request has a merge conflict."
	runs := []OperationRun{
		{ID: "run-1", Goal: reviewGoal(10), State: "completed", CreatedAt: now.Add(-20 * time.Minute), UpdatedAt: now.Add(-19*time.Minute - 30*time.Second), CostUSD: fptr(0.25), ReportPresent: bptr(true)},
		{ID: "run-2", Goal: incrementalGoal(11), State: "completed", CreatedAt: now.Add(-15 * time.Minute), UpdatedAt: now.Add(-14*time.Minute - 10*time.Second), ReportPresent: bptr(false)},
		{ID: "run-3", Goal: incrementalGoal(12), State: "failed", CreatedAt: now.Add(-8 * time.Minute), UpdatedAt: now.Add(-7*time.Minute - 40*time.Second)},
		{ID: "run-4", Goal: conflictGoal, State: "completed", CreatedAt: now.Add(-4 * time.Minute), UpdatedAt: now.Add(-3 * time.Minute), CostUSD: fptr(0.75)},
		{ID: "run-5", Goal: reviewGoal(14), State: "executing", CreatedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-time.Minute)},
		{ID: "run-6", Goal: reviewGoal(15), State: "completed", CreatedAt: now.Add(-6 * time.Minute), UpdatedAt: now.Add(-5*time.Minute - 50*time.Second), ReportPresent: bptr(false)},
		// Retry/duplicate delivery of the same run must not double-count.
		{ID: "run-1", Goal: reviewGoal(10), State: "completed", CreatedAt: now.Add(-20 * time.Minute), UpdatedAt: now.Add(-19*time.Minute - 30*time.Second), CostUSD: fptr(0.25), ReportPresent: bptr(true)},
		// Outside the window; a manual run must not count as a PR run.
		{ID: "run-old", Goal: reviewGoal(16), State: "completed", CreatedAt: now.Add(-25 * time.Hour), UpdatedAt: now.Add(-24*time.Hour - time.Minute), CostUSD: fptr(5), ReportPresent: bptr(true)},
		{ID: "manual", Goal: "not a PR run", State: "completed", CreatedAt: now.Add(-time.Minute), UpdatedAt: now, CostUSD: fptr(1)},
	}
	workers := []WorkerSummary{
		{ID: "w1", Health: "ready", Fresh: true, Capacity: 2, Active: 0},
		{ID: "w2", Health: "ready", Fresh: true, Capacity: 1, Active: 1},
		{ID: "w3", Health: "ready", Fresh: false, Capacity: 4, Active: 0},
	}
	return OperationsInput{
		WatchPresent: true, WatchObservedAt: now.Add(-3 * time.Minute), WatchRepo: repo, WatchJobs: watch,
		Claims:      claims,
		RunsPresent: true, RunsObservedAt: now.Add(-time.Minute), Runs: runs, Workers: workers,
	}
}

func TestBuildOperationsMetricsFixedClockFixture(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	input := operationsFixture(now)
	got := BuildOperationsMetrics(now, 24*time.Hour, input)

	if got.WindowSeconds != int64((24*time.Hour).Seconds()) || got.StaleAfterSeconds != 900 {
		t.Fatalf("window/staleness metadata: %+v", got)
	}
	if got.Stale || got.Sources.Watch.Stale || got.Sources.Ledger.Stale || got.Sources.Runs.Stale {
		t.Fatalf("expected fresh sources: %+v", got)
	}
	if got.Sources.Watch.ObservedAt == nil || !got.Sources.Watch.ObservedAt.Equal(now.Add(-3*time.Minute)) {
		t.Fatalf("watch timestamp: %+v", got.Sources.Watch)
	}
	if got.Sources.Runs.ObservedAt == nil || !got.Sources.Runs.ObservedAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("runs timestamp: %+v", got.Sources.Runs)
	}
	if got.Queue.Depth != 2 || got.Queue.OldestAgeSeconds == nil || *got.Queue.OldestAgeSeconds != 600 {
		t.Fatalf("queue: %+v", got.Queue)
	}
	if got.ActiveClaims != 2 || got.DistinctPRs != 6 {
		t.Fatalf("claims/prs: %d/%d", got.ActiveClaims, got.DistinctPRs)
	}
	wantRuns := OperationsOutcomes{Total: 6, Completed: 4, Failed: 1, Cancelled: 0, Executing: 1, Other: 0}
	if got.Runs != wantRuns {
		t.Fatalf("runs = %+v, want %+v", got.Runs, wantRuns)
	}
	if got.Reports.Available != 1 || got.Reports.Missing != 2 {
		t.Fatalf("reports = %+v", got.Reports)
	}
	if got.Latency.Samples != 5 || got.Latency.MedianSeconds == nil || *got.Latency.MedianSeconds != 30 || got.Latency.P95Seconds == nil || *got.Latency.P95Seconds != 60 {
		t.Fatalf("latency = %+v", got.Latency)
	}
	if got.Utilization == nil || got.Utilization.Active != 2 || got.Utilization.Capacity != 3 || got.Utilization.Percent == nil || *got.Utilization.Percent != 66.667 || got.Utilization.FreshWorkers != 2 || got.Utilization.TotalWorkers != 3 {
		t.Fatalf("utilization = %+v", got.Utilization)
	}
	if got.ObservedCost.ObservedUSD == nil || *got.ObservedCost.ObservedUSD != 1.0 || got.ObservedCost.KnownRuns != 2 || got.ObservedCost.UnknownRuns != 4 {
		t.Fatalf("cost = %+v", got.ObservedCost)
	}
	// Repeated reads/previews are deterministic and do not inflate counts.
	if second := BuildOperationsMetrics(now, 24*time.Hour, input); !reflect.DeepEqual(got, second) {
		t.Fatalf("non-deterministic metrics: %+v vs %+v", got, second)
	}
}

func TestBuildOperationsMetricsStaleAndUnknownCost(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	got := BuildOperationsMetrics(now, 24*time.Hour, OperationsInput{
		WatchPresent: true, WatchObservedAt: now.Add(-20 * time.Minute),
		WatchJobs:   []OperationWatchJob{{ID: "pr-a", Repo: "demo/api", Action: "review", PR: 1}},
		RunsPresent: true, RunsObservedAt: now.Add(-30 * time.Minute),
		Runs: []OperationRun{{ID: "run-1", Goal: "PR demo/api#1. Review the full PR diff", State: "completed", CreatedAt: now.Add(-40 * time.Minute), UpdatedAt: now.Add(-30 * time.Minute)}},
	})
	if !got.Stale || !got.Sources.Watch.Stale || !got.Sources.Runs.Stale || got.Sources.Ledger.Stale {
		t.Fatalf("stale flags: %+v", got)
	}
	if got.Queue.OldestAgeSeconds != nil {
		t.Fatalf("missing job observed_at must stay unknown: %+v", got.Queue)
	}
	if got.ObservedCost.ObservedUSD != nil || got.ObservedCost.KnownRuns != 0 || got.ObservedCost.UnknownRuns != 1 {
		t.Fatalf("unknown cost must not be fabricated: %+v", got.ObservedCost)
	}
	if got.Utilization != nil {
		t.Fatalf("missing workers must leave utilization unavailable: %+v", got.Utilization)
	}
}

func TestLoadOperationsMetricsReadsLocalSources(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cp := prCheckpoint{
		Version: 1, Repo: "demo/api", LastChange: now.Add(-2 * time.Minute),
		PRs:  map[int]prSnapshot{1: {State: "OPEN", Head: head, Items: map[string]activityValue{"draft": {State: "false"}}}},
		Jobs: []PRJob{{ID: "pr-1", Action: "review", Number: 1, Head: head, ObservedAt: now.Add(-4 * time.Minute)}},
	}
	watchPath := filepath.Join(dir, "pr-watch.json")
	raw, _ := json.Marshal(cp)
	if err := os.WriteFile(watchPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(dir, "worktree")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "temper-pr-report.json"), []byte(`{"result":"no_findings"}`), 0600); err != nil {
		t.Fatal(err)
	}
	runsPath := filepath.Join(dir, "temper.db")
	db, err := sql.Open("sqlite", "file:"+runsPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE runs (id TEXT PRIMARY KEY, goal TEXT, state TEXT, workspace TEXT, created_at TEXT, updated_at TEXT);
		CREATE TABLE events (id TEXT PRIMARY KEY, run_id TEXT, sequence INTEGER, type TEXT, timestamp TEXT, actor TEXT, data TEXT);`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO runs VALUES (?,?,?,?,?,?)`, "run-1",
		"PR demo/api#1. Head "+head+". Review the full PR diff against the merge base.", "completed", workspace,
		now.Add(-5*time.Minute).Format(time.RFC3339Nano), now.Add(-4*time.Minute).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO events VALUES (?,?,?,?,?,?,?)`, "e1", "run-1", 1, "run.completed",
		now.Add(-4*time.Minute).Format(time.RFC3339Nano), "runtime", `{"cost_usd":0.5}`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	claims := []DispatchClaim{{Repo: "demo/api", Role: "review", Job: "pr-1", Worker: "w1", Held: true, HeldSince: now.Add(-3 * time.Minute)}}
	got, err := LoadOperationsMetrics(ctx, now, 24*time.Hour, OperationsLoadOptions{
		WatchPath: watchPath, RunsDBPath: runsPath, Claims: claims,
		Workers: []WorkerSummary{{ID: "w1", Health: "ready", Fresh: true, Capacity: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Sources.Watch.Present || !got.Sources.Runs.Present || got.Queue.Depth != 0 || got.ActiveClaims != 1 ||
		got.Runs.Completed != 1 || got.Reports.Available != 1 || got.ObservedCost.ObservedUSD == nil || *got.ObservedCost.ObservedUSD != 0.5 {
		t.Fatalf("unexpected loaded metrics: %+v", got)
	}
	if got.Utilization == nil || got.Utilization.Active != 1 || got.Utilization.Capacity != 2 || got.Utilization.Percent == nil || *got.Utilization.Percent != 50 {
		t.Fatalf("utilization: %+v", got.Utilization)
	}
	// Malformed watch input fails loudly instead of returning zeroes.
	if err := os.WriteFile(watchPath, []byte(`{bad`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOperationsMetrics(ctx, now, 24*time.Hour, OperationsLoadOptions{WatchPath: watchPath}); err == nil {
		t.Fatal("malformed watch checkpoint accepted")
	}
	// Missing optional source is explicitly absent, not an error.
	missing, err := LoadOperationsMetrics(ctx, now, 24*time.Hour, OperationsLoadOptions{WatchPath: filepath.Join(dir, "absent.json")})
	if err != nil || missing.Sources.Watch.Present || missing.Sources.Runs.Present {
		t.Fatalf("missing source: %+v %v", missing.Sources, err)
	}
}
