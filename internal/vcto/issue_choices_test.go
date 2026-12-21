package vcto

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestIssueChoicesSkipsClosedAndSortsNewest(t *testing.T) {
	ctx := context.Background()
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	scope, err := Enroll([]string{"demo/api"}, []string{"team"})
	if err != nil {
		t.Fatal(err)
	}
	err = ledger.save(ctx, scope, time.Now(), observation{Issues: []ObservedIssue{
		{ID: "1", Identifier: "VAL-2", Title: "Older", State: "todo"},
		{ID: "2", Identifier: "VAL-10", Title: "Newer", State: "triage"},
		{ID: "3", Identifier: "VAL-3", Title: "Finished", State: "done"},
		{ID: "4", Identifier: "VAL-4", Title: "Dropped", State: "canceled"},
		{ID: "5", Identifier: "", Title: "Missing ref", State: "todo"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ledger.IssueChoices(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Identifier != "VAL-10" || got[0].State != "triage" || got[1].Identifier != "VAL-2" {
		t.Fatalf("choices: %+v", got)
	}
}
