package vcto

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reportStoreFixture(t *testing.T, dir, runID string) (reviewReport, string, []byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	report := reviewReport{
		reviewIdentity: reviewIdentity{Version: 1, Repo: "demo/api", PR: 3, Head: strings.Repeat("a", 40), RunID: runID},
		Result:         "findings",
		Findings:       []reviewFinding{{Path: "review.go", Line: 1, Severity: "high", Evidence: "specific evidence"}},
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	path := filepath.Join(dir, "temper-pr-report.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return report, path, raw
}

func TestAdmittedReviewReportSurvivesWorktreeDeletion(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	worktree := filepath.Join(t.TempDir(), "review-worktree")
	report, source, raw := reportStoreFixture(t, worktree, "run-durable")
	markdown := []byte("admitted Markdown\n")
	if err := os.WriteFile(filepath.Join(worktree, "temper-pr-report.md"), markdown, 0600); err != nil {
		t.Fatal(err)
	}
	ledger, err := OpenLedger(t.Context(), filepath.Join(state, "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	admission, err := ledger.admitReviewStored(t.Context(), report, source, strings.Repeat("b", 40), "dev", "independent")
	if err != nil {
		t.Fatal(err)
	}
	if admission.Path == source || admission.ContentDigest != fmt.Sprintf("%x", sha256.Sum256(raw)) || filepath.Base(admission.Path) != admission.ContentDigest+".json" {
		t.Fatalf("report is not content-addressed in durable storage: %+v", admission)
	}
	if rel, err := filepath.Rel(worktree, admission.Path); err != nil || filepath.IsLocal(rel) {
		t.Fatalf("admitted report remains in worktree: %q rel=%q err=%v", admission.Path, rel, err)
	}
	root := filepath.Dir(admission.Path)
	if info, err := os.Lstat(root); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("report store mode: %+v %v", info, err)
	}
	for _, path := range []string{admission.Path, admission.MarkdownPath} {
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatalf("unsafe durable report %q: %+v %v", path, info, err)
		}
	}
	storedMarkdown, err := os.ReadFile(admission.MarkdownPath)
	if err != nil || string(storedMarkdown) != string(markdown) {
		t.Fatalf("Markdown was not persisted: %q %v", storedMarkdown, err)
	}
	if err := os.RemoveAll(worktree); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("test worktree still exists: %v", err)
	}
	_, got, found, err := ledger.latestReviewAdmission(t.Context(), "demo/api", 3)
	if err != nil || !found || reviewDigest(got) != reviewDigest(report) {
		t.Fatalf("durable admission did not survive worktree deletion: found=%v report=%+v err=%v", found, got, err)
	}
	scope, err := Enroll([]string{"demo/api"}, []string{"pr-publish"})
	if err != nil {
		t.Fatal(err)
	}
	_, published, err := ledger.acceptedReview(t.Context(), scope, "demo/api", report.RunID)
	if err != nil || reviewDigest(published) != reviewDigest(report) {
		t.Fatalf("publication still needs the worktree: %+v %v", published, err)
	}
}

func TestDurableReviewReportContentValidation(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "state", "vcto.db")
	report, source, _ := reportStoreFixture(t, filepath.Join(dir, "worktree"), "run-digest")
	ledger, err := OpenLedger(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	admission, err := ledger.admitReviewStored(t.Context(), report, source, strings.Repeat("b", 40), "dev", "independent")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(admission.Path, []byte(`{"changed":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, found, err := ledger.latestReviewAdmission(t.Context(), "demo/api", 3)
	var unavailable *admittedReviewReportError
	if found || !errors.As(err, &unavailable) || !strings.Contains(err.Error(), "durable store") {
		t.Fatalf("content change was not rejected as recoverable: found=%v err=%v", found, err)
	}
	scope, _ := Enroll([]string{"demo/api"}, []string{"pr-publish"})
	if _, _, err := ledger.acceptedReview(t.Context(), scope, "demo/api", report.RunID); err == nil {
		t.Fatal("publication accepted changed durable content")
	}
}

func TestLegacyAdmissionNeverReadsWorktreePath(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "state", "vcto.db")
	report, source, _ := reportStoreFixture(t, filepath.Join(dir, "old-worktree"), "legacy-run")
	ledger, err := OpenLedger(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	count := len(report.Findings)
	legacy := reviewAdmission{
		reviewIdentity: report.reviewIdentity, Path: source, Base: strings.Repeat("b", 40), Author: "dev",
		Digest: reviewDigest(report), Reviewer: "independent", AcceptedAt: time.Now().UTC(), FindingsCount: &count,
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := Enroll([]string{"demo/api"}, []string{"pr-publish"})
	if _, err := ledger.db.ExecContext(t.Context(), `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns) VALUES (?,?,?,0,?,?)`, scope.key(), "review:"+report.RunID, "dispatch", string(data), time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	_, _, found, err := ledger.latestReviewAdmission(t.Context(), "demo/api", 3)
	var unavailable *admittedReviewReportError
	if found || !errors.As(err, &unavailable) || !strings.Contains(err.Error(), "legacy admission") {
		t.Fatalf("legacy worktree path was trusted: found=%v err=%v", found, err)
	}
}

func TestReviewReportStorePathSafety(t *testing.T) {
	t.Run("default uses XDG state", func(t *testing.T) {
		state := filepath.Join(t.TempDir(), "state")
		t.Setenv("XDG_STATE_HOME", state)
		got, err := reviewReportStorePath(DefaultLedgerPath)
		want := filepath.Join(state, "temper", "vcto", "reports")
		if err != nil || got != want {
			t.Fatalf("default report store=%q want %q err=%v", got, want, err)
		}
		t.Setenv("XDG_STATE_HOME", "relative/state")
		if _, err := reviewReportStorePath(DefaultLedgerPath); err == nil {
			t.Fatal("relative XDG_STATE_HOME accepted")
		}
	})
	t.Run("custom ledger configures sibling store", func(t *testing.T) {
		db := filepath.Join(t.TempDir(), "configured", "vcto.db")
		got, err := reviewReportStorePath(db)
		if err != nil || got != filepath.Join(filepath.Dir(db), "reports") {
			t.Fatalf("custom report store=%q err=%v", got, err)
		}
	})
	t.Run("inside Git checkout refused", func(t *testing.T) {
		dir := t.TempDir()
		checkout := filepath.Join(dir, "checkout")
		if err := os.MkdirAll(filepath.Join(checkout, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		db := filepath.Join(checkout, "state", "vcto.db")
		report, source, _ := reportStoreFixture(t, filepath.Join(dir, "source"), "inside-git")
		ledger, err := OpenLedger(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		defer ledger.Close()
		if _, err := ledger.admitReviewStored(t.Context(), report, source, strings.Repeat("b", 40), "dev", "independent"); err == nil || !strings.Contains(err.Error(), "outside every Git") {
			t.Fatalf("Git-contained report store accepted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(checkout, "state", "reports")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("report store created inside checkout: %v", err)
		}
	})
	t.Run("nonprivate store refused", func(t *testing.T) {
		dir := t.TempDir()
		db := filepath.Join(dir, "state", "vcto.db")
		report, source, _ := reportStoreFixture(t, filepath.Join(dir, "source"), "bad-mode")
		if err := os.MkdirAll(filepath.Join(dir, "state", "reports"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(dir, "state", "reports"), 0755); err != nil {
			t.Fatal(err)
		}
		ledger, err := OpenLedger(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		defer ledger.Close()
		if _, err := ledger.admitReviewStored(t.Context(), report, source, strings.Repeat("b", 40), "dev", "independent"); err == nil || !strings.Contains(err.Error(), "private") {
			t.Fatalf("nonprivate report store accepted: %v", err)
		}
	})
	t.Run("nonprivate durable file rejected", func(t *testing.T) {
		dir := t.TempDir()
		db := filepath.Join(dir, "state", "vcto.db")
		report, source, _ := reportStoreFixture(t, filepath.Join(dir, "source"), "file-mode")
		ledger, err := OpenLedger(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		defer ledger.Close()
		admission, err := ledger.admitReviewStored(t.Context(), report, source, strings.Repeat("b", 40), "dev", "independent")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(admission.Path, 0644); err != nil {
			t.Fatal(err)
		}
		_, _, _, err = ledger.latestReviewAdmission(t.Context(), "demo/api", 3)
		var unavailable *admittedReviewReportError
		if !errors.As(err, &unavailable) {
			t.Fatalf("nonprivate durable report accepted: %v", err)
		}
	})
}

func TestMergeScanQueuesBoundedReviewRecovery(t *testing.T) {
	for _, mode := range []string{"missing", "corrupt", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			db := filepath.Join(dir, "state", "vcto.db")
			report, source, _ := reportStoreFixture(t, filepath.Join(dir, "old-worktree"), "original-run")
			report.Result, report.Findings = "no_findings", []reviewFinding{}
			raw, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(source, raw, 0600); err != nil {
				t.Fatal(err)
			}
			ledger, err := OpenLedger(t.Context(), db)
			if err != nil {
				t.Fatal(err)
			}
			if mode != "legacy" {
				admission, err := ledger.admitReviewStored(t.Context(), report, source, strings.Repeat("b", 40), "dev", "independent")
				if err != nil {
					t.Fatal(err)
				}
				if mode == "missing" {
					err = os.Remove(admission.Path)
				} else {
					err = os.WriteFile(admission.Path, []byte(`{"corrupt":true}`), 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			} else {
				count := 0
				legacy := reviewAdmission{
					reviewIdentity: report.reviewIdentity, Path: source, Base: strings.Repeat("b", 40), Author: "dev",
					Digest: reviewDigest(report), Reviewer: "independent", AcceptedAt: time.Now().UTC(), FindingsCount: &count,
				}
				data, err := json.Marshal(legacy)
				if err != nil {
					t.Fatal(err)
				}
				scope, _ := Enroll([]string{"demo/api"}, []string{"pr-publish"})
				if _, err := ledger.db.ExecContext(t.Context(), `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns) VALUES (?,?,?,0,?,?)`, scope.key(), "review:"+report.RunID, "dispatch", string(data), time.Now().UnixNano()); err != nil {
					t.Fatal(err)
				}
			}
			if err := ledger.Close(); err != nil {
				t.Fatal(err)
			}

			head := report.Head
			mergeCalls := 0
			run := func(_ context.Context, args ...string) ([]byte, error) {
				joined := strings.Join(args, " ")
				switch {
				case args[0] == "run" && args[1] == "list":
					return []byte("[]"), nil
				case args[0] == "pr" && args[1] == "list":
					return []byte(fmt.Sprintf(`[{"number":3,"headRefOid":%q,"baseRefName":"main","state":"OPEN","isDraft":false}]`, head)), nil
				case args[0] == "pr" && args[1] == "view":
					return []byte(fmt.Sprintf(`{"number":3,"headRefOid":%q,"baseRefName":"main","state":"OPEN","mergeStateStatus":"CLEAN","reviewDecision":"APPROVED","mergeable":"MERGEABLE","isDraft":false,"author":{"login":"dev"}}`, head)), nil
				case args[0] == "pr" && args[1] == "checks":
					return []byte(`[{"name":"ci","bucket":"pass","state":"SUCCESS","workflow":"ci.yml"}]`), nil
				case args[0] == "api":
					return []byte(fmt.Sprintf(`[[{"id":1,"commit_id":%q,"state":"APPROVED","author_association":"MEMBER","submitted_at":%q,"user":{"login":"kyle","type":"User"}}]]`, head, time.Now().UTC().Format(time.RFC3339))), nil
				case args[0] == "pr" && args[1] == "merge":
					mergeCalls++
					return nil, fmt.Errorf("merge must remain blocked")
				}
				return nil, fmt.Errorf("unexpected gh call: %s", joined)
			}
			opts := OpenMergeOptions{Repo: "demo/api", DB: db, Apply: true,
				Policy: PRMergePolicy{Repo: "demo/api", Branches: []string{"main"}, AllowMerge: true}}
			jobID := reviewRecoveryJobID("demo/api", 3, head)
			for pass, state := range []string{"queued", "already_requested"} {
				reports, err := gateOpenMerges(t.Context(), opts, run)
				if err != nil || len(reports) != 1 {
					t.Fatalf("scan %d: reports=%+v err=%v", pass+1, reports, err)
				}
				got := reports[0]
				if got.State != "blocked" || got.Error != "" || got.IndependentReview != "unavailable" || !got.NeedsReview ||
					got.ReviewRecovery != state+":"+jobID || len(got.Blockers) == 0 || !strings.Contains(got.Blockers[0], "review") {
					t.Fatalf("scan %d did not queue a clear bounded recovery: %+v", pass+1, got)
				}
			}
			if mergeCalls != 0 {
				t.Fatalf("missing evidence merged %d times", mergeCalls)
			}
			ledger, err = OpenLedger(t.Context(), db)
			if err != nil {
				t.Fatal(err)
			}
			recoveries, err := ledger.reviewRecoveries(t.Context(), "demo/api")
			if err != nil || len(recoveries) != 1 || recoveries[0].JobID != jobID || recoveries[0].Reason == "" {
				t.Fatalf("duplicate or unclear recovery records: %+v err=%v", recoveries, err)
			}
			checkpoint := prCheckpoint{Version: 1, Repo: "demo/api", PRs: map[int]prSnapshot{
				3: {State: "OPEN", Head: head, Items: map[string]activityValue{"draft": {State: "false"}}},
			}}
			for i := 0; i < 2; i++ {
				jobs, err := ledger.reviewRecoveryJobs(t.Context(), checkpoint, map[string]DispatchClaim{}, time.Now())
				if err != nil || len(jobs) != 1 || jobs[0].ID != jobID || jobs[0].Action != "review" {
					t.Fatalf("recovery dispatch %d: jobs=%+v err=%v", i+1, jobs, err)
				}
			}
			// Even if the replacement admission is damaged too, the per-head
			// recovery key prevents an unbounded sequence of fresh reviews.
			replacement := report
			replacement.RunID = "replacement-run"
			replacementRaw, _ := json.Marshal(replacement)
			if err := os.WriteFile(source, replacementRaw, 0600); err != nil {
				t.Fatal(err)
			}
			admission, err := ledger.admitReviewStored(t.Context(), replacement, source, strings.Repeat("b", 40), "dev", "independent")
			if err != nil {
				t.Fatal(err)
			}
			jobs, err := ledger.reviewRecoveryJobs(t.Context(), checkpoint, map[string]DispatchClaim{}, time.Now())
			if err != nil || len(jobs) != 0 {
				t.Fatalf("valid replacement did not satisfy recovery: jobs=%+v err=%v", jobs, err)
			}
			if err := os.Remove(admission.Path); err != nil {
				t.Fatal(err)
			}
			if err := ledger.Close(); err != nil {
				t.Fatal(err)
			}
			reports, err := gateOpenMerges(t.Context(), opts, run)
			if err != nil || len(reports) != 1 || reports[0].ReviewRecovery != "already_requested:"+jobID {
				t.Fatalf("recovery loop was not bounded: reports=%+v err=%v", reports, err)
			}
		})
	}
}

func TestReviewRecoverySameHeadDifferentPRs(t *testing.T) {
	ledger, err := OpenLedger(t.Context(), filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	head := strings.Repeat("a", 40)
	now := time.Now().UTC()
	wantJobs := map[int]string{}
	for _, pr := range []int{3, 4} {
		recovery, created, err := ledger.requestReviewRecovery(t.Context(), "demo/api", pr, head, "old-run", "missing durable report", now)
		if err != nil || !created || recovery.PR != pr {
			t.Fatalf("PR %d first recovery: %+v created=%v err=%v", pr, recovery, created, err)
		}
		wantJobs[pr] = reviewRecoveryJobID("demo/api", pr, head)
		if recovery.JobID != wantJobs[pr] {
			t.Fatalf("PR %d job=%q want %q", pr, recovery.JobID, wantJobs[pr])
		}
	}
	if wantJobs[3] == wantJobs[4] {
		t.Fatalf("different PRs share job ID %q", wantJobs[3])
	}
	for _, pr := range []int{3, 4, 3, 4} {
		recovery, created, err := ledger.requestReviewRecovery(t.Context(), "demo/api", pr, head, "old-run", "missing durable report", now.Add(time.Minute))
		if err != nil || created || recovery.JobID != wantJobs[pr] || !recovery.RequestedAt.Equal(now) {
			t.Fatalf("PR %d replay was not idempotent: %+v created=%v err=%v", pr, recovery, created, err)
		}
	}
	recoveries, err := ledger.reviewRecoveries(t.Context(), "demo/api")
	if err != nil || len(recoveries) != 2 {
		t.Fatalf("same-head recoveries=%+v err=%v", recoveries, err)
	}
	seen := map[int]bool{}
	for _, recovery := range recoveries {
		seen[recovery.PR] = true
	}
	if !seen[3] || !seen[4] {
		t.Fatalf("missing independent recovery: %+v", recoveries)
	}
	checkpoint := prCheckpoint{Version: 1, Repo: "demo/api", PRs: map[int]prSnapshot{
		3: {State: "OPEN", Head: head, Items: map[string]activityValue{"draft": {State: "false"}}},
		4: {State: "OPEN", Head: head, Items: map[string]activityValue{"draft": {State: "false"}}},
	}}
	for pass := 0; pass < 2; pass++ {
		jobs, err := ledger.reviewRecoveryJobs(t.Context(), checkpoint, map[string]DispatchClaim{}, now)
		if err != nil || len(jobs) != 2 {
			t.Fatalf("recovery jobs pass %d: %+v err=%v", pass+1, jobs, err)
		}
		got := map[int]string{}
		for _, job := range jobs {
			got[job.Number] = job.ID
		}
		for pr, want := range wantJobs {
			if got[pr] != want {
				t.Fatalf("recovery jobs pass %d: got %+v want %+v", pass+1, got, wantJobs)
			}
		}
	}
}
