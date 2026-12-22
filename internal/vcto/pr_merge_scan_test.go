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
}
