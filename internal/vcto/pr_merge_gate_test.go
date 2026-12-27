package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mergeFixture struct {
	head, base     string
	draft, dirty   bool
	decision       string
	checkState     string
	mergeState     string
	reviews        string
	mergeRefused   bool
	timeoutMerge   bool
	verifyOpen     bool
	verifyFails    bool
	allowAdmin     bool
	workflowRuns   string
	reviewsAfter   string
	decisionAfter  string
	staleDismissed bool
	dismissCalls   int
	mergeCalls     int
}

// TestPRMergeGate composes the existing GitHub review gate with the opt-in
// repository policy, controller-admitted independent review evidence, an
// unpaused ledger and an exact head — with no protection bypass anywhere.
func TestPRMergeGate(t *testing.T) {
	dir := t.TempDir()
	head := strings.Repeat("a", 40)
	mergeSHA := strings.Repeat("e", 40)
	f := &mergeFixture{head: head, base: "main", decision: "APPROVED", checkState: "SUCCESS",
		reviews: `[{"id":1,"commit_id":"` + head + `","state":"APPROVED","author_association":"MEMBER","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"kyle","type":"User"}}]`}
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case args[0] == "run" && args[1] == "list":
			if f.workflowRuns == "" {
				return []byte("[]"), nil
			}
			return []byte(f.workflowRuns), nil
		case args[0] == "pr" && args[1] == "view" && strings.Contains(joined, "mergeCommit"):
			if f.verifyFails {
				return nil, errors.New("view failed")
			}
			if f.verifyOpen {
				return []byte(`{"number":3,"state":"OPEN","headRefOid":"` + head + `","mergedAt":null,"mergeCommit":{"oid":""}}`), nil
			}
			return []byte(`{"number":3,"state":"MERGED","headRefOid":"` + head + `","mergedAt":"2026-12-19T00:00:00Z","mergeCommit":{"oid":"` + mergeSHA + `"}}`), nil
		case args[0] == "pr" && args[1] == "view":
			state, mergeable := "OPEN", "MERGEABLE"
			mergeState := "CLEAN"
			if f.dirty {
				mergeState, mergeable = "DIRTY", "CONFLICTING"
			} else if f.mergeState != "" {
				mergeState = f.mergeState
			}
			decision := f.decision
			if f.staleDismissed && f.decisionAfter != "" {
				decision = f.decisionAfter
			}
			return []byte(fmt.Sprintf(`{"number":3,"headRefOid":%q,"baseRefName":%q,"state":%q,"mergeStateStatus":%q,"reviewDecision":%q,"mergeable":%q,"isDraft":%t,"author":{"login":"dev"}}`,
				f.head, f.base, state, mergeState, decision, mergeable, f.draft)), nil
		case args[0] == "pr" && args[1] == "checks":
			return []byte(`[{"name":"ci","bucket":"pass","state":"` + f.checkState + `","workflow":"ci.yml"}]`), nil
		case args[0] == "pr" && args[1] == "merge":
			f.mergeCalls++
			admin := false
			for _, a := range args {
				if strings.EqualFold(a, "--admin") {
					admin = true
				} else if strings.Contains(strings.ToLower(a), "bypass") {
					t.Fatalf("unexpected protection bypass argument: %v", args)
				}
			}
			if admin != f.allowAdmin {
				t.Fatalf("admin flag=%v, want %v: %v", admin, f.allowAdmin, args)
			}
			if !strings.Contains(joined, "--squash") || !strings.Contains(joined, "--match-head-commit "+head) {
				t.Fatalf("merge not pinned to the exact head: %v", args)
			}
			if f.timeoutMerge {
				return nil, context.DeadlineExceeded
			}
			if f.mergeRefused {
				return nil, errors.New("required status checks have not passed: protected branch")
			}
			return []byte("merged"), nil
		case args[0] == "api":
			if strings.Contains(joined, "dismissPullRequestReview") {
				if !strings.Contains(joined, "id=PRR_stale") {
					t.Fatalf("unexpected stale review id: %v", args)
				}
				f.staleDismissed = true
				f.dismissCalls++
				return []byte(`{"data":{"dismissPullRequestReview":{"pullRequestReview":{"id":"PRR_stale","state":"DISMISSED"}}}}`), nil
			}
			// --paginate --slurp yields an array of pages; f.reviews is one page.
			reviews := f.reviews
			if f.staleDismissed && f.reviewsAfter != "" {
				reviews = f.reviewsAfter
			}
			return []byte("[" + reviews + "]"), nil
		}
		return nil, fmt.Errorf("unexpected gh call: %v", args)
	}
	admit := func(name, atHead, result string, findings []reviewFinding, reviewer string) string {
		t.Helper()
		db := filepath.Join(dir, "ledger-"+name+".db")
		l, err := OpenLedger(context.Background(), db)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		report := reviewReport{reviewIdentity{Version: 1, Repo: "demo/api", PR: 3, Head: atHead, RunID: "run-" + name}, result, findings}
		path := filepath.Join(dir, "report-"+name+".json")
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := l.admitReview(context.Background(), report, path, "base-sha-00000000000000000000000000000000000000", "dev", reviewer); err != nil {
			t.Fatal(err)
		}
		return db
	}
	policy := PRMergePolicy{Repo: "demo/api", Branches: []string{"main"}, AllowMerge: true}
	opts := func(db string) PRMergeOptions {
		return PRMergeOptions{Repo: "demo/api", PR: 3, Head: head, DB: db, Policy: policy}
	}
	gate := func(o PRMergeOptions, apply bool) (PRMergeReport, error) {
		o.Apply = apply
		return gateProtectedMerge(context.Background(), o, run)
	}
	blocked := func(t *testing.T, o PRMergeOptions, want string) {
		t.Helper()
		calls := f.mergeCalls
		if _, err := gate(o, true); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
		if f.mergeCalls != calls {
			t.Fatalf("blocked merge attempted the write (%s)", want)
		}
	}

	clean := admit("clean", head, "no_findings", nil, "independent")

	// Preview: all gates green, no write performed.
	preview, err := gate(opts(clean), false)
	if err != nil || preview.State != "preview" || !preview.Ready || preview.IndependentReview != "clean" ||
		preview.Reviewer != "independent" || len(preview.Blockers) != 0 || f.mergeCalls != 0 {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	// Apply: squash at the pinned head, verified merge SHA, audited receipt.
	merged, err := gate(opts(clean), true)
	if err != nil || merged.State != "merged" || merged.MergeCommit != mergeSHA || f.mergeCalls != 1 {
		t.Fatalf("apply: %+v %v calls=%d", merged, err, f.mergeCalls)
	}
	// Duplicate delivery is idempotent: replay reports the receipt.
	replay, err := gate(opts(clean), true)
	if err != nil || replay.State != "already_merged" || replay.MergeCommit != mergeSHA || f.mergeCalls != 1 {
		t.Fatalf("replay: %+v %v calls=%d", replay, err, f.mergeCalls)
	}
	if l, err := OpenLedger(context.Background(), clean); err != nil {
		t.Fatal(err)
	} else {
		merges, err := l.PerformanceMerges(context.Background())
		l.Close()
		if err != nil || len(merges) != 1 || merges[0].PR != 3 || merges[0].Head != head || merges[0].MergeCommit != mergeSHA {
			t.Fatalf("merge outcome not journaled: %+v %v", merges, err)
		}
	}

	// Fresh ledger per negative case; each must refuse without any merge call.
	fresh := func(t *testing.T) PRMergeOptions {
		t.Helper()
		name := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
		return opts(admit(name, head, "no_findings", nil, "independent"))
	}
	t.Run("stale head", func(t *testing.T) {
		o := fresh(t)
		o.Head = strings.Repeat("b", 40)
		blocked(t, o, "current PR head differs")
	})
	t.Run("evidence missing", func(t *testing.T) {
		o := opts(filepath.Join(dir, "ledger-empty.db"))
		l, err := OpenLedger(context.Background(), o.DB)
		if err != nil {
			t.Fatal(err)
		}
		l.Close()
		blocked(t, o, "no clean admitted independent review")
	})
	t.Run("evidence stale", func(t *testing.T) {
		o := opts(admit("oldhead", strings.Repeat("c", 40), "no_findings", nil, "independent"))
		blocked(t, o, "is not at this head")
	})
	t.Run("unresolved findings", func(t *testing.T) {
		o := opts(admit("findings", head, "findings",
			[]reviewFinding{{Path: "x.go", Line: 1, Severity: "high", Evidence: "bug"}}, "independent"))
		blocked(t, o, "unresolved findings")
	})
	t.Run("no independent reviewer", func(t *testing.T) {
		o := opts(admit("noreviewer", head, "no_findings", nil, ""))
		blocked(t, o, "no clean admitted independent review")
	})
	t.Run("revoked approval", func(t *testing.T) {
		f.reviews = `[{"id":2,"commit_id":"` + head + `","state":"CHANGES_REQUESTED","author_association":"MEMBER","submitted_at":"2026-12-19T01:00:00Z","user":{"login":"kyle","type":"User"}}]`
		f.decision = "CHANGES_REQUESTED"
		defer func() {
			f.reviews, f.decision = `[{"id":1,"commit_id":"`+head+`","state":"APPROVED","author_association":"MEMBER","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"kyle","type":"User"}}]`, "APPROVED"
		}()
		blocked(t, fresh(t), "changes requested")
	})
	t.Run("pending CI", func(t *testing.T) {
		f.checkState = "PENDING"
		defer func() { f.checkState = "SUCCESS" }()
		blocked(t, fresh(t), "required check is not successful")
	})
	t.Run("draft", func(t *testing.T) {
		f.draft = true
		defer func() { f.draft = false }()
		blocked(t, fresh(t), "not open and ready")
	})
	t.Run("conflict", func(t *testing.T) {
		f.dirty = true
		defer func() { f.dirty = false }()
		blocked(t, fresh(t), "clean, mergeable")
	})
	t.Run("self-review approval", func(t *testing.T) {
		f.reviews = `[{"id":3,"commit_id":"` + head + `","state":"APPROVED","author_association":"OWNER","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"dev","type":"User"}}]`
		defer func() {
			f.reviews = `[{"id":1,"commit_id":"` + head + `","state":"APPROVED","author_association":"MEMBER","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"kyle","type":"User"}}]`
		}()
		blocked(t, fresh(t), "no qualifying independent approval")
	})
	t.Run("unapproved base branch", func(t *testing.T) {
		o := fresh(t)
		o.Policy.Branches = []string{"develop"}
		blocked(t, o, "not an approved merge target")
	})
	t.Run("policy off", func(t *testing.T) {
		o := fresh(t)
		o.Policy.AllowMerge = false
		if _, err := gate(o, true); err == nil || !strings.Contains(err.Error(), "allow_merge") {
			t.Fatalf("policy off merged: %v", err)
		}
	})
	t.Run("paused repository", func(t *testing.T) {
		o := fresh(t)
		l, err := OpenLedger(context.Background(), o.DB)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.SetPause(context.Background(), &Pause{Scope: PauseScopeRepository, Target: "demo/api", Reason: "operator hold", Until: time.Now().Add(time.Hour)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		l.Close()
		blocked(t, o, "repository paused")
	})
	t.Run("protected branch refusal", func(t *testing.T) {
		f.mergeRefused, f.verifyOpen = true, true
		defer func() { f.mergeRefused, f.verifyOpen = false, false }()
		o := fresh(t)
		if _, err := gate(o, true); err == nil || !strings.Contains(err.Error(), "claim retained") {
			t.Fatalf("protection refusal not held: %v", err)
		}
		if _, err := gate(o, true); err == nil || !strings.Contains(err.Error(), "already attempted") {
			t.Fatalf("uncertain merge retried blindly: %v", err)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		f.timeoutMerge, f.verifyOpen = true, true
		defer func() { f.timeoutMerge, f.verifyOpen = false, false }()
		o := fresh(t)
		if _, err := gate(o, true); err == nil || !strings.Contains(err.Error(), "claim retained") {
			t.Fatalf("timeout not held: %v", err)
		}
		if _, err := gate(o, true); err == nil || !strings.Contains(err.Error(), "already attempted") {
			t.Fatalf("timed-out merge retried blindly: %v", err)
		}
	})
	// Opt-in admin override: green checks + one current-head review, no
	// unresolved change request, even when GitHub review rules block and the
	// Temper independent-review evidence is stale.
	defaultReviews := f.reviews
	restoreOverrideFixture := func() {
		f.decision, f.mergeState, f.reviews, f.allowAdmin = "APPROVED", "", defaultReviews, false
	}
	t.Run("stale change request dismissed after current-head approval", func(t *testing.T) {
		oldHead := strings.Repeat("b", 40)
		stale := `{"id":1,"node_id":"PRR_stale","commit_id":"` + oldHead + `","state":"CHANGES_REQUESTED","author_association":"NONE","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"cursor[bot]","type":"Bot"}}`
		good := `{"id":2,"node_id":"PRR_good","commit_id":"` + head + `","state":"APPROVED","author_association":"MEMBER","submitted_at":"2026-12-19T01:00:00Z","user":{"login":"kyle","type":"User"}}`
		dismissed := `{"id":1,"node_id":"PRR_stale","commit_id":"` + oldHead + `","state":"DISMISSED","author_association":"NONE","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"cursor[bot]","type":"Bot"}}`
		oldReviews, oldAfter, oldDecision, oldDecisionAfter := f.reviews, f.reviewsAfter, f.decision, f.decisionAfter
		f.reviews = "[" + stale + "," + good + "]"
		f.reviewsAfter = "[" + dismissed + "," + good + "]"
		f.decision, f.decisionAfter = "CHANGES_REQUESTED", "APPROVED"
		f.staleDismissed, f.dismissCalls = false, 0
		defer func() {
			f.reviews, f.reviewsAfter, f.decision, f.decisionAfter = oldReviews, oldAfter, oldDecision, oldDecisionAfter
			f.staleDismissed, f.dismissCalls = false, 0
		}()
		o := opts(admit("stale-review", head, "no_findings", nil, "independent"))
		o.Policy.AllowStaleReviewDismissal = true
		preview, err := gate(o, false)
		if err != nil || f.dismissCalls != 0 || len(preview.StaleChangesRequested) == 0 || preview.Ready {
			t.Fatalf("stale preview: %+v calls=%d err=%v", preview, f.dismissCalls, err)
		}
		merged, err := gate(o, true)
		if err != nil || merged.State != "merged" || f.dismissCalls != 1 || len(merged.StaleReviewsDismissed) == 0 || merged.MergeCommit != mergeSHA {
			t.Fatalf("stale apply: %+v calls=%d err=%v", merged, f.dismissCalls, err)
		}
	})

	t.Run("current-head change request is not dismissed", func(t *testing.T) {
		current := `{"id":1,"node_id":"PRR_current","commit_id":"` + head + `","state":"CHANGES_REQUESTED","author_association":"NONE","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"cursor[bot]","type":"Bot"}}`
		good := `{"id":2,"node_id":"PRR_good","commit_id":"` + head + `","state":"APPROVED","author_association":"MEMBER","submitted_at":"2026-12-19T01:00:00Z","user":{"login":"kyle","type":"User"}}`
		oldReviews, oldDecision := f.reviews, f.decision
		f.reviews = "[" + current + "," + good + "]"
		f.decision = "CHANGES_REQUESTED"
		f.staleDismissed, f.dismissCalls = false, 0
		defer func() {
			f.reviews, f.decision = oldReviews, oldDecision
			f.staleDismissed, f.dismissCalls = false, 0
		}()
		o := opts(admit("current-review", head, "no_findings", nil, "independent"))
		o.Policy.AllowStaleReviewDismissal = true
		if _, err := gate(o, true); err == nil || !strings.Contains(err.Error(), "unresolved changes requested") || f.dismissCalls != 0 {
			t.Fatalf("current change request was not preserved: err=%v calls=%d", err, f.dismissCalls)
		}
	})

	t.Run("pending deploy after final review blocks without claiming", func(t *testing.T) {
		o := fresh(t)
		o.Apply = true
		checks, calls := 0, f.mergeCalls
		late := func(ctx context.Context, args ...string) ([]byte, error) {
			if args[0] == "pr" && args[1] == "checks" {
				checks++
			}
			if checks >= 2 && args[0] == "run" {
				return []byte(`[{"databaseId":10,"workflowName":"Deploy production","status":"pending"}]`), nil
			}
			return run(ctx, args...)
		}
		r, err := gateProtectedMerge(t.Context(), o, late)
		if err == nil || !strings.Contains(err.Error(), "Deploy production") || r.Ready || f.mergeCalls != calls {
			t.Fatalf("late deploy: %+v err=%v calls=%d", r, err, f.mergeCalls)
		}
		if r, err := gate(o, true); err != nil || r.State != "merged" || f.mergeCalls != calls+1 {
			t.Fatalf("retry after deploy: %+v err=%v calls=%d", r, err, f.mergeCalls)
		}
	})
	t.Run("main deployment in progress blocks", func(t *testing.T) {
		f.workflowRuns = `[{"databaseId":9,"workflowName":"Deploy to GCP","status":"in_progress","conclusion":"","headSha":"` + head + `","displayTitle":"deploy"}]`
		defer func() { f.workflowRuns = "" }()
		blocked(t, fresh(t), "main deployment in progress")
	})
	t.Run("admin override eligible", func(t *testing.T) {
		f.decision, f.mergeState, f.allowAdmin = "REVIEW_REQUIRED", "BLOCKED", true
		f.reviews = `[{"id":9,"commit_id":"` + head + `","state":"COMMENTED","author_association":"NONE","submitted_at":"2026-12-19T02:00:00Z","user":{"login":"independent-reviewer","type":"User"}}]`
		defer restoreOverrideFixture()
		o := opts(admit("override-stale", strings.Repeat("c", 40), "no_findings", nil, "independent"))
		o.Policy.AllowAdminOverride = true
		preview, err := gate(o, false)
		if err != nil || !preview.Ready || !preview.AdminOverride || preview.IndependentReview != "stale" || len(preview.Blockers) != 0 {
			t.Fatalf("override preview: %+v %v", preview, err)
		}
		merged, err := gate(o, true)
		if err != nil || merged.State != "merged" || !merged.AdminOverride || merged.MergeCommit != mergeSHA {
			t.Fatalf("override apply: %+v %v", merged, err)
		}
	})
	t.Run("admin override default off refuses", func(t *testing.T) {
		f.decision, f.mergeState = "REVIEW_REQUIRED", "BLOCKED"
		f.reviews = `[{"id":9,"commit_id":"` + head + `","state":"COMMENTED","author_association":"NONE","submitted_at":"2026-12-19T02:00:00Z","user":{"login":"independent-reviewer","type":"User"}}]`
		defer restoreOverrideFixture()
		blocked(t, fresh(t), "review requirements are not satisfied")
	})
	t.Run("admin override still requires review", func(t *testing.T) {
		f.decision, f.mergeState, f.allowAdmin = "REVIEW_REQUIRED", "BLOCKED", true
		f.reviews = `[]`
		defer restoreOverrideFixture()
		o := fresh(t)
		o.Policy.AllowAdminOverride = true
		blocked(t, o, "no qualifying independent approval")
	})
	t.Run("admin override still blocks pending CI", func(t *testing.T) {
		f.decision, f.mergeState, f.allowAdmin, f.checkState = "REVIEW_REQUIRED", "BLOCKED", true, "PENDING"
		f.reviews = `[{"id":9,"commit_id":"` + head + `","state":"COMMENTED","author_association":"NONE","submitted_at":"2026-12-19T02:00:00Z","user":{"login":"independent-reviewer","type":"User"}}]`
		defer func() {
			restoreOverrideFixture()
			f.checkState = "SUCCESS"
		}()
		o := fresh(t)
		o.Policy.AllowAdminOverride = true
		blocked(t, o, "required check is not successful")
	})
	t.Run("admin override still blocks changes requested", func(t *testing.T) {
		f.decision, f.mergeState, f.allowAdmin = "CHANGES_REQUESTED", "BLOCKED", true
		f.reviews = `[{"id":9,"commit_id":"` + head + `","state":"CHANGES_REQUESTED","author_association":"MEMBER","submitted_at":"2026-12-19T02:00:00Z","user":{"login":"kyle","type":"User"}}]`
		defer restoreOverrideFixture()
		o := fresh(t)
		o.Policy.AllowAdminOverride = true
		blocked(t, o, "changes requested")
	})
	t.Run("admin override still blocks conflict", func(t *testing.T) {
		f.decision, f.mergeState, f.allowAdmin, f.dirty = "REVIEW_REQUIRED", "BLOCKED", true, true
		f.reviews = `[{"id":9,"commit_id":"` + head + `","state":"COMMENTED","author_association":"NONE","submitted_at":"2026-12-19T02:00:00Z","user":{"login":"independent-reviewer","type":"User"}}]`
		defer func() {
			restoreOverrideFixture()
			f.dirty = false
		}()
		o := fresh(t)
		o.Policy.AllowAdminOverride = true
		blocked(t, o, "clean, mergeable")
	})
	t.Run("unverified read-back", func(t *testing.T) {
		f.verifyFails = true
		defer func() { f.verifyFails = false }()
		o := fresh(t)
		if _, err := gate(o, true); err == nil || !strings.Contains(err.Error(), "claim retained") {
			t.Fatalf("unverified merge accepted: %v", err)
		}
	})
}

func TestMergeDeployStatusCoverage(t *testing.T) {
	for _, status := range []string{"pending", "in_progress", "queued", "waiting", "requested"} {
		t.Run(status, func(t *testing.T) {
			run := func(_ context.Context, args ...string) ([]byte, error) {
				cmd := strings.Join(args, " ")
				if !strings.Contains(cmd, "--branch main ") {
					t.Fatalf("unscoped query: %s", cmd)
				}
				if strings.Contains(cmd, "--status "+status) {
					return []byte(fmt.Sprintf(`[{"databaseId":7,"workflowName":"Deploy API","status":%q}]`, status)), nil
				}
				return []byte(`[]`), nil // not in the recent runs
			}
			if got := finalDeployBlockers(t.Context(), "demo/api", run); len(got) != 1 || !strings.Contains(got[0], "Deploy API run 7") {
				t.Fatalf("missed %s deployment: %v", status, got)
			}
		})
	}
	for _, raw := range []string{"null", `[{}]`, `[`, `[` + strings.Repeat(`{"workflowName":"CI","status":"queued"},`, 99) + `{"workflowName":"CI","status":"queued"}]`} {
		run := func(context.Context, ...string) ([]byte, error) { return []byte(raw), nil }
		if got := finalDeployBlockers(t.Context(), "demo/api", run); len(got) == 0 {
			t.Fatal("incomplete deploy status was treated as idle")
		}
	}
}

func TestStaleDeployDoesNotBlockMerge(t *testing.T) {
	now := time.Now()
	stale := now.Add(-72 * time.Hour).Format(time.RFC3339)
	fresh := now.Add(-10 * time.Minute).Format(time.RFC3339)
	for _, tc := range []struct {
		name    string
		created string
		blocked bool
	}{
		{"queued weeks ago", stale, false},
		{"queued minutes ago", fresh, true},
		{"unknown time", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(context.Context, ...string) ([]byte, error) {
				return []byte(fmt.Sprintf(`[{"databaseId":9,"workflowName":"Deploy to GCP","status":"queued","createdAt":%q}]`, tc.created)), nil
			}
			got := deployRunBlockers(t.Context(), "demo/api", run, "queued")
			if tc.blocked != (len(got) > 0) {
				t.Fatalf("blocked=%v want=%v: %v", len(got) > 0, tc.blocked, got)
			}
		})
	}
}

// TestPRMergeGateLinearHandoff verifies the read-only gate check: with
// linear_handoff enabled the merge is blocked until the linked issue is
// handed off (In Review + PR attached, verified by the stubbed Linear read),
// and missing policy pins are a hard configuration error. No Linear write
// happens in the gate either way.
func TestPRMergeGateLinearHandoff(t *testing.T) {
	dir := t.TempDir()
	head := strings.Repeat("a", 40)
	head2 := strings.Repeat("b", 40)
	viewHead := head
	viewPR := 3
	mergeSHA := strings.Repeat("e", 40)
	mergeCalls := 0
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case args[0] == "run" && args[1] == "list":
			return []byte("[]"), nil
		case args[0] == "pr" && args[1] == "view" && strings.Contains(joined, "mergeCommit"):
			return []byte(fmt.Sprintf(`{"number":%d,"state":"MERGED","headRefOid":%q,"mergedAt":"2026-12-19T00:00:00Z","mergeCommit":{"oid":%q}}`, viewPR, viewHead, mergeSHA)), nil
		case args[0] == "pr" && args[1] == "view":
			return []byte(fmt.Sprintf(`{"number":%d,"headRefOid":%q,"headRefName":"feat/val-42","baseRefName":"main","state":"OPEN","mergeStateStatus":"CLEAN","reviewDecision":"APPROVED","mergeable":"MERGEABLE","isDraft":false,"author":{"login":"dev"}}`, viewPR, viewHead)), nil
		case args[0] == "pr" && args[1] == "checks":
			return []byte(`[{"name":"ci","bucket":"pass","state":"SUCCESS","workflow":"ci.yml"}]`), nil
		case args[0] == "pr" && args[1] == "merge":
			mergeCalls++
			return []byte("merged"), nil
		case args[0] == "api":
			return []byte(`[[{"id":1,"commit_id":"` + viewHead + `","state":"APPROVED","author_association":"MEMBER","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"kyle","type":"User"}}]]`), nil
		}
		return nil, fmt.Errorf("unexpected gh call: %v", args)
	}
	db := filepath.Join(dir, "ledger.db")
	l, err := OpenLedger(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	report := reviewReport{reviewIdentity{Version: 1, Repo: "demo/api", PR: 3, Head: head, RunID: "run-handoff"}, "no_findings", nil}
	path := filepath.Join(dir, "report.json")
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.admitReview(context.Background(), report, path, "base-sha-00000000000000000000000000000000000000", "dev", "independent"); err != nil {
		t.Fatal(err)
	}
	report2 := reviewReport{reviewIdentity{Version: 1, Repo: "demo/api", PR: 4, Head: head2, RunID: "run-handoff-2"}, "no_findings", nil}
	data2, err := json.Marshal(report2)
	if err != nil {
		t.Fatal(err)
	}
	path2 := filepath.Join(dir, "report2.json")
	if err := os.WriteFile(path2, data2, 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.admitReview(context.Background(), report2, path2, "base-sha-00000000000000000000000000000000000000", "dev", "independent"); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()

	origCheck := checkLinearHandoffLink
	defer func() { checkLinearHandoffLink = origCheck }()
	linked := false
	checkLinearHandoffLink = func(_ context.Context, _ PRMergePolicy, _ string, _ int, branch string) (string, bool, error) {
		if branch != "feat/val-42" {
			t.Fatalf("gate branch = %q, want feat/val-42", branch)
		}
		return "VAL-42", linked, nil
	}

	basePolicy := PRMergePolicy{Repo: "demo/api", Branches: []string{"main"}, AllowMerge: true,
		LinearHandoff: true, LinearProfile: "vala", LinearTeam: "team-1", LinearOwner: "owner-1"}
	opts := func(p PRMergePolicy) PRMergeOptions {
		return PRMergeOptions{Repo: "demo/api", PR: 3, Head: head, DB: db, Policy: p, Apply: true}
	}

	// Unlinked: blocked before any merge write.
	if _, err := gateProtectedMerge(context.Background(), opts(basePolicy), run); err == nil || !strings.Contains(err.Error(), "linear handoff") {
		t.Fatalf("unlinked handoff must block merge, got %v", err)
	}
	if mergeCalls != 0 {
		t.Fatalf("blocked merge attempted the write")
	}

	// Missing required pins (profile/team): configuration error, also
	// before any write. linear_owner is optional.
	badPins := basePolicy
	badPins.LinearTeam = ""
	if _, err := gateProtectedMerge(context.Background(), opts(badPins), run); err == nil || !strings.Contains(err.Error(), "linear_handoff requires") {
		t.Fatalf("missing pins must error, got %v", err)
	}
	if mergeCalls != 0 {
		t.Fatalf("pin error attempted the write")
	}

	// Linked: merge proceeds and the report records the handoff.
	linked = true
	merged, err := gateProtectedMerge(context.Background(), opts(basePolicy), run)
	if err != nil || merged.State != "merged" || merged.LinearHandoff != "linked:VAL-42" || mergeCalls != 1 {
		t.Fatalf("linked handoff: %+v %v calls=%d", merged, err, mergeCalls)
	}

	// Empty owner pin on a fresh PR/head: the full merge path executes
	// (team-only scoping), not the already-merged shortcut.
	viewHead = head2
	viewPR = 4
	noOwner := basePolicy
	noOwner.LinearOwner = ""
	fresh := PRMergeOptions{Repo: "demo/api", PR: 4, Head: head2, DB: db, Policy: noOwner, Apply: true}
	merged, err = gateProtectedMerge(context.Background(), fresh, run)
	if err != nil || merged.State != "merged" || merged.LinearHandoff != "linked:VAL-42" || mergeCalls != 2 {
		t.Fatalf("empty owner pin fresh merge: %+v %v calls=%d", merged, err, mergeCalls)
	}
}
