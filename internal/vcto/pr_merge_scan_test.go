package vcto

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestGateOpenMerges(t *testing.T) {
	headA := strings.Repeat("a", 40)
	headB := strings.Repeat("b", 40)
	mergeSHA := strings.Repeat("e", 40)
	var mergeCalls []string
	merged := map[int]bool{}
	run := func(_ context.Context, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case args[0] == "run" && args[1] == "list":
			return []byte("[]"), nil
		case args[0] == "pr" && args[1] == "list":
			return []byte(fmt.Sprintf(`[{"number":3,"headRefOid":%q,"baseRefName":"main","state":"OPEN","isDraft":false},{"number":4,"headRefOid":%q,"baseRefName":"main","state":"OPEN","isDraft":false}]`, headA, headB)), nil
		case args[0] == "pr" && args[1] == "view" && strings.Contains(joined, "mergeCommit"):
			n := 0
			fmt.Sscanf(joined, "pr view %d", &n)
			if n == 3 && merged[3] {
				return []byte(`{"number":3,"state":"MERGED","headRefOid":"` + headA + `","mergedAt":"2026-12-19T00:00:00Z","mergeCommit":{"oid":"` + mergeSHA + `"}}`), nil
			}
			return []byte(`{"number":3,"state":"OPEN","headRefOid":"` + headA + `","mergedAt":null,"mergeCommit":{"oid":""}}`), nil
		case args[0] == "pr" && args[1] == "view":
			n := 0
			fmt.Sscanf(joined, "pr view %d", &n)
			head := headA
			if n == 4 {
				head = headB
			}
			return []byte(fmt.Sprintf(`{"number":%d,"headRefOid":%q,"baseRefName":"main","state":"OPEN","mergeStateStatus":"BLOCKED","reviewDecision":"REVIEW_REQUIRED","mergeable":"MERGEABLE","isDraft":false,"author":{"login":"dev"}}`, n, head)), nil
		case args[0] == "pr" && args[1] == "checks":
			return []byte(`[{"name":"ci","bucket":"pass","state":"SUCCESS","workflow":"ci.yml"}]`), nil
		case args[0] == "pr" && args[1] == "merge":
			mergeCalls = append(mergeCalls, joined)
			merged[3] = true
			return []byte("merged"), nil
		case args[0] == "api":
			if strings.Contains(joined, "/pulls/3/reviews") {
				return []byte(`[[{"id":1,"commit_id":"` + headA + `","state":"COMMENTED","author_association":"NONE","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"reviewer","type":"User"}}]]`), nil
			}
			return []byte(`[[]]`), nil
		}
		return nil, fmt.Errorf("unexpected gh call: %v", args)
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "ledger.db")
	l, err := OpenLedger(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	o := OpenMergeOptions{
		Repo: "demo/api", DB: db,
		Policy: PRMergePolicy{Repo: "demo/api", Branches: []string{"main"}, AllowMerge: true, AllowAdminOverride: true},
	}
	preview, err := gateOpenMerges(context.Background(), o, run)
	if err != nil || len(preview) != 2 {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	byNum := map[int]PRMergeReport{}
	for _, r := range preview {
		byNum[r.PR] = r
	}
	if !byNum[3].Ready || !byNum[3].AdminOverride || byNum[3].State != "preview" {
		t.Fatalf("PR 3 preview = %+v", byNum[3])
	}
	if byNum[4].Ready || byNum[4].State != "blocked" || len(byNum[4].Blockers) == 0 || len(mergeCalls) != 0 {
		t.Fatalf("PR 4 preview = %+v calls=%v", byNum[4], mergeCalls)
	}

	o.Apply = true
	applied, err := gateOpenMerges(context.Background(), o, run)
	if err != nil || len(applied) != 2 {
		t.Fatalf("apply: %+v %v", applied, err)
	}
	byNum = map[int]PRMergeReport{}
	for _, r := range applied {
		byNum[r.PR] = r
	}
	if byNum[3].State != "merged" || byNum[3].MergeCommit != mergeSHA || !byNum[3].AdminOverride {
		t.Fatalf("PR 3 apply = %+v", byNum[3])
	}
	if byNum[4].State != "blocked" || byNum[4].Ready {
		t.Fatalf("PR 4 apply = %+v", byNum[4])
	}
	if len(mergeCalls) != 1 || !strings.Contains(mergeCalls[0], "--admin") || !strings.Contains(mergeCalls[0], "--squash") || !strings.Contains(mergeCalls[0], "--match-head-commit "+headA) {
		t.Fatalf("merge calls = %v", mergeCalls)
	}

	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprintf("two ready PRs uncertain=%t", uncertain), func(t *testing.T) {
			opts := o
			opts.DB = filepath.Join(t.TempDir(), "ledger.db")
			ledger, err := OpenLedger(t.Context(), opts.DB)
			if err != nil {
				t.Fatal(err)
			}
			ledger.Close()
			calls := 0
			both := func(ctx context.Context, args ...string) ([]byte, error) {
				if args[0] == "api" && strings.Contains(strings.Join(args, " "), "/pulls/4/reviews") {
					return []byte(`[[{"id":2,"commit_id":"` + headB + `","state":"COMMENTED","author_association":"NONE","submitted_at":"2026-12-19T00:00:00Z","user":{"login":"reviewer","type":"User"}}]]`), nil
				}
				if args[0] == "pr" && args[1] == "merge" {
					calls++
					if uncertain {
						merged[3] = false
						return nil, context.DeadlineExceeded
					}
				}
				return run(ctx, args...)
			}
			want := "merged"
			if uncertain {
				want = "error"
			}
			reports, err := gateOpenMerges(t.Context(), opts, both)
			if err != nil || len(reports) != 2 || reports[0].State != want || !reports[1].Ready || reports[1].State != "deferred" || calls != 1 {
				t.Fatalf("reports=%+v calls=%d err=%v", reports, calls, err)
			}
		})
	}
}

func TestConcurrentMergeScans(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "ledger.db")
	l, err := OpenLedger(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	o := OpenMergeOptions{Repo: "demo/api", DB: db, Apply: true,
		Policy: PRMergePolicy{Repo: "demo/api", Branches: []string{"main"}, AllowMerge: true}}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := gateOpenMerges(ctx, o, func(ctx context.Context, args ...string) ([]byte, error) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil, context.Canceled
		})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("first scan failed before listing PRs: %v", err)
	}
	list := func(context.Context, ...string) ([]byte, error) { return []byte("[]"), nil }
	other := o
	other.Repo = "Demo/API"
	if _, err := gateOpenMerges(ctx, other, list); err == nil || !strings.Contains(err.Error(), "merge lock") {
		t.Errorf("competing scan: %v", err)
	}
	pinned := PRMergeOptions{Repo: o.Repo, DB: db, PR: 9, Head: strings.Repeat("a", 40), Policy: o.Policy, Apply: true}
	if _, err := gateProtectedMerge(ctx, pinned, list); err == nil || !strings.Contains(err.Error(), "merge lock") {
		t.Errorf("competing pinned merge: %v", err)
	}
	other.Apply = false
	if _, err := gateOpenMerges(ctx, other, list); err != nil {
		t.Errorf("preview blocked: %v", err)
	}
	other.Repo, other.Policy.Repo, other.Apply = "demo/web", "demo/web", true
	if _, err := gateOpenMerges(ctx, other, list); err != nil {
		t.Errorf("other repository blocked: %v", err)
	}
	close(release)
	if err := <-done; err == nil {
		t.Fatal("missing list error")
	}
	if _, err := gateOpenMerges(ctx, o, list); err != nil {
		t.Fatalf("lock not released after list error: %v", err)
	}
}
