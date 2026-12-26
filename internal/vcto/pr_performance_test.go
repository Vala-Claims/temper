package vcto

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func performanceWorker(id, identity, health string, fresh bool) WorkerSummary {
	return WorkerSummary{ID: id, Identity: identity, Agent: "omp", Provider: "spark",
		Health: health, Roles: []string{"review"}, Capacity: 2, Fresh: fresh}
}

func performanceClaim(repo, job, worker, outcome string, at time.Time) DispatchClaim {
	return DispatchClaim{Repo: repo, Role: "review", Job: job, Worker: worker,
		Outcome: outcome, HeldSince: at, HeldSinceKnown: true}
}

// TestBuildWorkerPerformance scores deterministic fixtures: sparse data,
// missing costs, outliers, retries, ineligible and unknown workers,
// explainable ranks, and advice that can never override operator selection.
func TestBuildWorkerPerformance(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	workers := []WorkerSummary{
		performanceWorker("w-good", "alice", "ready", true),
		performanceWorker("w-meh", "bob", "ready", true),
		performanceWorker("w-stale", "carol", "degraded", true),
		performanceWorker("w-noid", "", "ready", true),
	}
	claims := []DispatchClaim{
		performanceClaim("demo/api", "job-1", "w-good", "completed:run-1", ago(2*time.Hour)),
		performanceClaim("demo/api", "job-2", "w-good", "completed:run-2", ago(90*time.Minute)),
		performanceClaim("demo/api", "job-3", "w-good", "completed:run-3", ago(80*time.Minute)),
		performanceClaim("demo/api", "job-4", "w-good", "failed:run-4", ago(time.Hour)),
		performanceClaim("demo/api", "job-5", "w-meh", "completed:run-5", ago(70*time.Minute)),
		performanceClaim("demo/api", "job-6", "w-stale", "completed:run-6", ago(60*time.Minute)),
		performanceClaim("demo/api", "job-7", "w-ghost", "completed:run-7", ago(50*time.Minute)),
		performanceClaim("demo/api", "job-10", "w-good", "completed:run-10", ago(45*time.Minute)),
		performanceClaim("demo/api", "job-8", "w-good", "completed:run-8", ago(30*24*time.Hour)),
	}
	run := func(id, goal string, seconds float64, cost *float64, at time.Time) OperationRun {
		return OperationRun{ID: id, Goal: goal, State: "completed", CreatedAt: at,
			UpdatedAt: at.Add(time.Duration(seconds * float64(time.Second))), CostUSD: cost}
	}
	cost := func(v float64) *float64 { return &v }
	runs := []OperationRun{
		run("run-1", "Review the full PR diff for demo/api#1.", 60, cost(0.10), ago(2*time.Hour)),
		run("run-2", "Review the full PR diff for demo/api#2.", 70, nil, ago(90*time.Minute)),
		run("run-3", "Review the full PR diff for demo/api#3.", 100000, cost(0.20), ago(80*time.Minute)),
		run("run-4", "Review the full PR diff for demo/api#4.", 5, nil, ago(time.Hour)),
		run("run-5", "Review the full PR diff for demo/api#5.", 30, cost(0.05), ago(70*time.Minute)),
		run("run-6", "Review the full PR diff for demo/api#6.", 10, nil, ago(60*time.Minute)),
		run("run-7", "Review the full PR diff for demo/api#7.", 8, nil, ago(50*time.Minute)),
		run("run-10", "Classify the listed comments.", 8, nil, ago(45*time.Minute)),
		run("run-8", "Review the full PR diff for demo/api#8.", 99, cost(9), ago(30*24*time.Hour)),
	}
	head := strings.Repeat("a", 40)
	reviews := []performanceReview{
		{Reviewer: "alice", Repo: "demo/api", PR: 1, Head: head, Findings: 2, Admitted: ago(10 * time.Minute), HasCounts: true},
		{Reviewer: "alice", Repo: "demo/api", PR: 2, Head: head, Findings: 0, Admitted: ago(5 * time.Minute), HasCounts: true},
		{Reviewer: "alice", Repo: "demo/api", PR: 3, Head: head, Findings: 9, Admitted: ago(30 * 24 * time.Hour), HasCounts: true},
		{Reviewer: "bob", Repo: "demo/api", PR: 4, Head: head, Findings: 1, Admitted: ago(8 * time.Minute), HasCounts: true},
	}
	verifies := []performanceVerify{
		{Repo: "demo/api", PR: 1, Run: "v1", Fixer: "alice", Head: head, State: "passed", Eligible: true, At: ago(30 * time.Minute)},
		{Repo: "demo/api", PR: 1, Run: "v2", Fixer: "alice", Head: head, State: "failed", At: ago(20 * time.Minute)},
		{Repo: "demo/api", PR: 1, Run: "v3", Fixer: "alice", Head: head, State: "passed", Eligible: true, At: ago(15 * time.Minute)},
		{Repo: "demo/api", PR: 9, Run: "v4", Fixer: "ghost-fixer", Head: head, State: "passed", Eligible: true, At: ago(12 * time.Minute)},
	}
	rechecks := []performanceRecheck{
		{Repo: "demo/api", PR: 1, Run: "rc1", Reviewer: "bob", Head: head, Regressed: 1, At: ago(10 * time.Minute)},
		{Repo: "demo/api", PR: 4, Run: "rc2", Reviewer: "bob", Head: head, Unverifiable: 2, At: ago(6 * time.Minute)},
		{Repo: "demo/api", PR: 7, Run: "rc3", Reviewer: "bob", Head: head, Unresolved: 1, At: ago(4 * time.Minute)},
	}
	input := PerformanceInput{Workers: workers, Claims: claims, Runs: runs, Reviews: reviews, Verifies: verifies, Rechecks: rechecks}
	report := BuildWorkerPerformance(now, 24*time.Hour, input)
	if !report.Advisory || report.WindowSeconds != 86400 {
		t.Fatalf("report header: %+v", report)
	}
	byWorker := map[string]WorkerPerformance{}
	for _, w := range report.Workers {
		byWorker[w.Worker] = w
	}
	alice := byWorker["w-good"]
	if len(alice.Tasks) != 2 || !alice.Eligible || alice.Rank != 1 || !strings.Contains(alice.RankReason, "accepted fix") {
		t.Fatalf("alice: %+v", alice)
	}
	var review, remediation *TaskPerformance
	for i := range alice.Tasks {
		if alice.Tasks[i].Task == "review" {
			review = &alice.Tasks[i]
		} else {
			remediation = &alice.Tasks[i]
		}
	}
	if review.ValidatedReports != 2 || review.FindingsReported != 2 || review.Completed != 3 || review.Failed != 1 ||
		review.Inconclusive != 1 || review.Samples != 6 || review.MedianLatencySeconds == nil || *review.MedianLatencySeconds != 70 {
		t.Fatalf("alice review: %+v", review)
	}
	if review.CostSamples != 2 || review.MissingCost != 1 || review.ObservedCostUSD == nil || *review.ObservedCostUSD != 0.3 {
		t.Fatalf("alice review cost: %+v", review)
	}
	if review.Confidence != "medium" {
		t.Fatalf("alice review confidence: %+v", review)
	}
	if remediation.AcceptedFixes != 2 || remediation.Inconclusive != 1 || remediation.Regressions != 1 || remediation.Samples != 3 {
		t.Fatalf("alice remediation: %+v", remediation)
	}
	bob := byWorker["w-meh"]
	if bob.Rank != 2 || !strings.Contains(bob.RankReason, "validated review report") {
		t.Fatalf("bob: %+v", bob)
	}
	var bobReview *TaskPerformance
	for i := range bob.Tasks {
		if bob.Tasks[i].Task == "review" {
			bobReview = &bob.Tasks[i]
		}
	}
	if bobReview.ValidatedReports != 1 || bobReview.Inconclusive != 2 || bobReview.MedianLatencySeconds == nil || *bobReview.MedianLatencySeconds != 30 {
		t.Fatalf("bob review: %+v", bobReview)
	}
	if c := byWorker["w-stale"]; c.Rank != 0 || c.Eligible || !strings.Contains(strings.Join(c.GateFailures, ";"), "degraded") {
		t.Fatalf("ineligible worker ranked: %+v", c)
	}
	if n := byWorker["w-noid"]; n.Rank != 0 || n.Eligible {
		t.Fatalf("identity-less worker ranked: %+v", n)
	}
	if g, ok := byWorker["unknown:ghost-fixer"]; !ok || g.Rank != 0 {
		t.Fatalf("unknown fixer missing: %+v", byWorker)
	}
	joined := strings.Join(report.Notes, "\n")
	for _, want := range []string{
		"claim for worker w-ghost has no inventory entry",
		"no prior verified fix to attribute",
		"1 completed runs had no evidence-backed task type",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing note %q in %q", want, joined)
		}
	}
	if strings.Contains(joined, "run-8") || strings.Contains(joined, "alice predates") {
		t.Fatalf("out-of-window evidence leaked: %q", joined)
	}
	// Deterministic: identical inputs yield identical reports.
	second := BuildWorkerPerformance(now, 24*time.Hour, input)
	if !reflect.DeepEqual(report, second) {
		t.Fatal("scoring is not deterministic")
	}
	// Sparse data: a single sample stays low-confidence and never invents cost.
	sparse := BuildWorkerPerformance(now, 24*time.Hour, PerformanceInput{
		Workers:  workers[:1],
		Reviews:  []performanceReview{{Reviewer: "alice", Repo: "demo/api", PR: 1, Head: head, Admitted: ago(time.Minute), HasCounts: true}},
		Verifies: nil, Claims: nil, Runs: nil, Rechecks: nil,
	})
	if len(sparse.Workers) != 1 || sparse.Workers[0].Tasks[0].Samples != 1 || sparse.Workers[0].Tasks[0].Confidence != "low" ||
		sparse.Workers[0].Tasks[0].ObservedCostUSD != nil {
		t.Fatalf("sparse scoring: %+v", sparse)
	}
}

// TestLoadWorkerPerformance wires the ledger readers, the inventory and the
// optional run store together without inventing missing data.
func TestLoadWorkerPerformance(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "ledger.db")
	l, err := OpenLedger(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	report := reviewReport{reviewIdentity{Version: 1, Repo: "demo/api", PR: 3, Head: strings.Repeat("b", 40), RunID: "r1"},
		"findings", []reviewFinding{{Path: "x.go", Line: 1, Severity: "high", Evidence: "e"}}}
	path := filepath.Join(dir, "report.json")
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.admitReview(context.Background(), report, path, strings.Repeat("c", 40), "dev", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := l.journalPerformance(context.Background(), prVerifyScope, "verify:v1", performanceVerify{
		Repo: "demo/api", PR: 3, Run: "v1", Fixer: "alice", Head: strings.Repeat("b", 40),
		State: "passed", Eligible: true, At: time.Now().UTC(),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := l.journalPerformance(context.Background(), prRecheckScope, "recheck:rc1", performanceRecheck{
		Repo: "demo/api", PR: 3, Run: "rc1", Reviewer: "alice", Head: strings.Repeat("b", 40),
		Resolved: 1, At: time.Now().UTC(),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	l.Close()
	workers := filepath.Join(dir, "workers.json")
	if err := os.WriteFile(workers, []byte(`{"workers":[{"id":"w1","identity":"alice","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["review"],"capacity":2,"health":"ready","observed_at":"`+time.Now().UTC().Format(time.RFC3339)+`","valid_for_seconds":600}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	ledger, err := OpenLedger(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	now := time.Now().UTC()
	got, err := LoadWorkerPerformance(context.Background(), now, 24*time.Hour, ledger, PerformanceLoadOptions{WorkersPath: workers})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Workers) != 1 || got.Workers[0].Identity != "alice" || got.Workers[0].Rank != 1 {
		t.Fatalf("loaded report: %+v", got)
	}
	var review, remediation *TaskPerformance
	for i := range got.Workers[0].Tasks {
		switch got.Workers[0].Tasks[i].Task {
		case "review":
			review = &got.Workers[0].Tasks[i]
		case "remediation":
			remediation = &got.Workers[0].Tasks[i]
		}
	}
	if review == nil || review.ValidatedReports != 1 || review.FindingsReported != 1 {
		t.Fatalf("review task: %+v", review)
	}
	if remediation == nil || remediation.AcceptedFixes != 1 {
		t.Fatalf("remediation task: %+v", remediation)
	}
	if _, err := LoadWorkerPerformance(context.Background(), now, 24*time.Hour, ledger, PerformanceLoadOptions{WorkersPath: filepath.Join(dir, "absent.json")}); err == nil {
		t.Fatal("missing inventory accepted")
	}
}

func TestPerformanceMergeOutcomes(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	headA := strings.Repeat("a", 40)
	headB := strings.Repeat("b", 40)
	headC := strings.Repeat("c", 40)
	workers := []WorkerSummary{
		performanceWorker("w-a", "alice", "ready", true),
		performanceWorker("w-b", "bob", "ready", true),
	}
	reviews := []performanceReview{
		{Reviewer: "alice", Repo: "demo/api", PR: 1, Head: headA, Findings: 1, Admitted: ago(10 * time.Minute), HasCounts: true},
		{Reviewer: "bob", Repo: "demo/api", PR: 2, Head: headB, Findings: 1, Admitted: ago(10 * time.Minute), HasCounts: true},
	}
	verifies := []performanceVerify{
		{Repo: "demo/api", PR: 1, Run: "v1", Fixer: "alice", Head: headA, State: "passed", Eligible: true, At: ago(8 * time.Minute)},
	}
	merges := []performanceMerge{
		{Repo: "demo/api", PR: 1, Head: headA, MergeCommit: headA, At: ago(5 * time.Minute)},
		{Repo: "demo/api", PR: 2, Head: headB, MergeCommit: headB, At: ago(4 * time.Minute)},
		{Repo: "demo/api", PR: 9, Head: headC, MergeCommit: headC, At: ago(3 * time.Minute)},
	}
	report := BuildWorkerPerformance(now, 24*time.Hour, PerformanceInput{
		Workers: workers, Reviews: reviews, Verifies: verifies, Merges: merges,
	})
	byWorker := map[string]WorkerPerformance{}
	for _, w := range report.Workers {
		byWorker[w.Worker] = w
	}
	alice := byWorker["w-a"]
	bob := byWorker["w-b"]
	if alice.Rank != 1 || bob.Rank != 2 {
		t.Fatalf("merge-weighted ranks wrong: alice=%d bob=%d", alice.Rank, bob.Rank)
	}
	if !strings.Contains(alice.RankReason, "merged PR") {
		t.Fatalf("alice rank reason missing merges: %q", alice.RankReason)
	}
	var review, remediation *TaskPerformance
	for i := range alice.Tasks {
		switch alice.Tasks[i].Task {
		case "review":
			review = &alice.Tasks[i]
		case "remediation":
			remediation = &alice.Tasks[i]
		}
	}
	if review == nil || review.MergedPRs != 1 || remediation == nil || remediation.MergedPRs != 1 {
		t.Fatalf("alice merged attribution: review=%+v remediation=%+v", review, remediation)
	}
	var bobReview *TaskPerformance
	for i := range bob.Tasks {
		if bob.Tasks[i].Task == "review" {
			bobReview = &bob.Tasks[i]
		}
	}
	if bobReview == nil || bobReview.MergedPRs != 1 {
		t.Fatalf("bob merged attribution: %+v", bobReview)
	}
	if !strings.Contains(strings.Join(report.Notes, "\n"), "merge of demo/api#9 has no matching head review or verified fix") {
		t.Fatalf("missing unattributed merge note: %v", report.Notes)
	}
}

func TestPerformanceMergesLoad(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	head := strings.Repeat("a", 40)
	l, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.journalPerformance(context.Background(), prMergeOutcomeScope, "merged:demo/api#1",
		performanceMerge{Repo: "demo/api", PR: 1, Head: head, MergeCommit: head, At: now}, now); err != nil {
		t.Fatal(err)
	}
	merges, err := l.PerformanceMerges(context.Background())
	if err != nil || len(merges) != 1 || merges[0].PR != 1 || merges[0].Head != head || merges[0].MergeCommit != head {
		t.Fatalf("merges = %+v err=%v", merges, err)
	}
}

func TestBuildRankPreferences(t *testing.T) {
	report := PerformanceReport{Workers: []WorkerPerformance{
		{Worker: "thin", Eligible: true, Rank: 1, Tasks: []TaskPerformance{{Task: "review", Samples: 2, Confidence: "medium"}}},
		{Worker: "proven", Eligible: true, Rank: 2, Tasks: []TaskPerformance{
			{Task: "review", Samples: 4, Confidence: "medium"},
			{Task: "remediation", Samples: 9, Confidence: "high"},
		}},
		{Worker: "blocked", Eligible: false, Rank: 1, Tasks: []TaskPerformance{{Task: "review", Samples: 40, Confidence: "high"}}},
		{Worker: "noisy", Eligible: true, Rank: 1, Tasks: []TaskPerformance{{Task: "review", Samples: 50, Confidence: "low"}}},
		{Worker: "unranked", Eligible: true, Rank: 0, Tasks: []TaskPerformance{{Task: "review", Samples: 40, Confidence: "high"}}},
	}}
	prefs := buildRankPreferences(report, "review", 0)
	if len(prefs) != 1 {
		t.Fatalf("review prefs = %+v, want only proven", prefs)
	}
	got := prefs["proven"]
	if got.Rank != 2 || got.Task != "review" || got.Confidence != "medium" || got.Samples != 4 {
		t.Fatalf("proven review preference = %+v", got)
	}
	// Remediation evidence must not steer review jobs, and vice versa.
	if got := buildRankPreferences(report, "remediation", 0)["proven"]; got.Samples != 9 || got.Confidence != "high" {
		t.Fatalf("proven remediation preference = %+v", got)
	}
	if prefs := buildRankPreferences(report, "review", 10); len(prefs) != 0 {
		t.Fatalf("min-samples gate ignored: %+v", prefs)
	}
}
