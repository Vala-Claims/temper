package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestConductorPassObserveOnly(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	github := func(context.Context, string) ([]ObservedPR, error) {
		return []ObservedPR{{PullRequest: PullRequest{Repo: "o/r", Number: 1, Title: "t", State: "open"}, Head: "abc", Branch: "val-1-x"}}, nil
	}
	linear := func(_ context.Context, team string) ([]ObservedIssue, error) {
		return []ObservedIssue{{ID: "uuid-1", Identifier: "VAL-1", Team: team, Title: "t", State: "in_review", UpdatedAt: now}}, nil
	}
	probe := func(context.Context, string) ([]ExternalSession, error) {
		return []ExternalSession{{Agent: "codex", Scoped: true}, {Agent: "goose", Scoped: false}}, nil
	}
	var schedCalls int
	schedule := func(context.Context, ScheduleOptions) (ScheduleReport, error) {
		schedCalls++
		return ScheduleReport{Repo: "o/r", PRs: []SchedulePRReport{{Number: 1, Action: "requested"}}}, nil
	}
	opts := ConductorOptions{Repo: "o/r", Teams: []string{"team-uuid-1"}, LedgerPath: dir + "/vcto.db", Checkout: "/tmp", MinWorkers: 1}

	// Observe-only: no schedule call.
	report, err := ConductorPass(context.Background(), opts, now, github, linear, probe, schedule, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.OpenPRs != 1 || report.InReview != 1 {
		t.Fatalf("counts %+v", report)
	}
	if report.ActiveWorkers != 1 {
		t.Fatalf("scoped occupancy %d", report.ActiveWorkers)
	}
	if schedCalls != 0 {
		t.Fatalf("observe-only must not schedule, got %d", schedCalls)
	}

	// Apply: schedule runs once. A later scan time so the save is strictly newer.
	opts.Apply = true
	if _, err := ConductorPass(context.Background(), opts, now.Add(time.Second), github, linear, probe, schedule, nil); err != nil {
		t.Fatal(err)
	}
	if schedCalls != 1 {
		t.Fatalf("apply should schedule once, got %d", schedCalls)
	}

	// Identical scan time: the superseded save is a benign no-op.
	if _, err := ConductorPass(context.Background(), opts, now.Add(time.Second), github, linear, probe, schedule, nil); err != nil {
		t.Fatalf("identical scan should be a no-op: %v", err)
	}
	if schedCalls != 2 {
		t.Fatalf("apply should schedule again, got %d", schedCalls)
	}
}

func TestConductorPassRequiresScope(t *testing.T) {
	if _, err := ConductorPass(context.Background(), ConductorOptions{Teams: []string{"team-uuid-1"}}, time.Now(), nil, nil, nil, nil, nil); err == nil {
		t.Fatal("missing repo should error")
	}
	if _, err := ConductorPass(context.Background(), ConductorOptions{Repo: "o/r"}, time.Now(), nil, nil, nil, nil, nil); err == nil {
		t.Fatal("missing team should error")
	}
}

func TestRunConductorOnce(t *testing.T) {
	dir := t.TempDir()
	github := func(context.Context, string) ([]ObservedPR, error) { return nil, nil }
	linear := func(_ context.Context, _ string) ([]ObservedIssue, error) { return nil, nil }
	opts := ConductorOptions{Repo: "o/r", Teams: []string{"team-uuid-1"}, LedgerPath: dir + "/vcto.db"}
	var out bytes.Buffer
	if err := RunConductor(context.Background(), opts, 0, &out, github, linear, nil, nil, nil); err != nil {
		t.Fatalf("once pass: %v", err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("conductor ")) || !bytes.HasSuffix(out.Bytes(), []byte(" repo=o/r prs=0 review=0 progress=0 workers=0\n")) {
		t.Fatalf("unexpected default output: %q", out.String())
	}
}

func TestConductorPassTriageStage(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	github := func(context.Context, string) ([]ObservedPR, error) { return nil, nil }
	linear := func(context.Context, string) ([]ObservedIssue, error) { return nil, nil }
	var lastOpts TriageSweepOptions
	sweep := func(ctx context.Context, opts TriageSweepOptions) (TriageSweepPlan, error) {
		lastOpts = opts
		return TriageSweepPlan{Issues: []TriageSweepIssue{
			{Issue: "VAL-1", Blockers: []string{}},
			{Issue: "VAL-2", Blockers: []string{"no configured route for this issue"}},
		}}, nil
	}
	opts := ConductorOptions{
		Repo: "o/r", Teams: []string{"team-uuid-1"}, LedgerPath: dir + "/vcto.db",
		Triage: &TriageSweepOptions{Teams: []string{"team-uuid-1"}},
	}
	report, err := ConductorPass(context.Background(), opts, now, github, linear, nil, nil, sweep)
	if err != nil {
		t.Fatal(err)
	}
	if report.TriageFound != 2 || report.TriageApplied != 0 {
		t.Fatalf("preview counts %+v", report)
	}
	if lastOpts.Apply {
		t.Fatal("observe-only pass must not write triage")
	}

	opts.Apply = true
	report, err = ConductorPass(context.Background(), opts, now.Add(time.Second), github, linear, nil, nil, sweep)
	if err != nil {
		t.Fatal(err)
	}
	if report.TriageFound != 2 || report.TriageApplied != 1 {
		t.Fatalf("apply counts %+v", report)
	}
	// This exact document is also decoded by TemperCore tests.
	want, err := os.ReadFile("testdata/conductor-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(report, "", "  ")
	if err != nil || !bytes.Equal(got, bytes.TrimSpace(want)) {
		t.Fatalf("unexpected conductor contract: %s (%v)", got, err)
	}
	if !lastOpts.Apply {
		t.Fatal("apply pass must forward Apply to the sweep")
	}

	// A sweep refusal fails the whole pass loudly — honest data, no silent.
	failing := func(ctx context.Context, _ TriageSweepOptions) (TriageSweepPlan, error) {
		return TriageSweepPlan{}, context.DeadlineExceeded
	}
	if _, err := ConductorPass(context.Background(), opts, now.Add(time.Second), github, linear, nil, nil, failing); err == nil {
		t.Fatal("sweep failure should surface")
	}
}
