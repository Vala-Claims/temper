package vcto

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAcceptancePreview(t *testing.T) {
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	fixture, err := os.ReadFile("testdata/acceptance.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		edit    func(*acceptanceBundle)
		at      time.Time
		blocker string
		invalid bool
	}{
		{name: "complete multi PR"},
		{name: "missing second PR", edit: func(b *acceptanceBundle) { b.Runs = b.Runs[:1] }, blocker: "demo/web#9 / web-production: no acceptance run"},
		{name: "rollback", edit: func(b *acceptanceBundle) { b.Runs[1].After.Revision = b.Changes[0].Revision }, blocker: "does not match"},
		{name: "manual backfill", edit: func(b *acceptanceBundle) { b.Manual = []string{"backfill"} }, blocker: "manual work remains pending"},
		{name: "failed run", edit: func(b *acceptanceBundle) { b.Runs[0].Results[0].Status = "fail" }, blocker: "no passing result"},
		{name: "missing result", edit: func(b *acceptanceBundle) { b.Runs[0].Results = nil }, blocker: "synthetic-read is missing"},
		{name: "credential URL", edit: func(b *acceptanceBundle) { b.Runs[0].Results[0].Evidence += "?token=test" }, blocker: "no passing result"},
		{name: "stale", at: now.Add(24 * time.Hour), blocker: "24-hour window"},
		{name: "future", at: now.Add(-10 * time.Minute), blocker: "not be in the future"},
		{name: "duplicate run", edit: func(b *acceptanceBundle) { b.Runs = append(b.Runs, b.Runs[0]) }, invalid: true},
		{name: "no manual work declaration", edit: func(b *acceptanceBundle) { b.Manual = nil }, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := fixture
			if tc.edit != nil {
				var b acceptanceBundle
				if err := json.Unmarshal(data, &b); err != nil {
					t.Fatal(err)
				}
				tc.edit(&b)
				data, err = json.Marshal(b)
				if err != nil {
					t.Fatal(err)
				}
			}
			at := tc.at
			if at.IsZero() {
				at = now
			}
			got, err := ReadAcceptancePreview(bytes.NewReader(data), at)
			if tc.invalid {
				if err == nil {
					t.Fatal("expected invalid bundle to be rejected")
				}
				return
			}
			if err != nil || got.EvidenceComplete != (tc.blocker == "") || !strings.Contains(strings.Join(got.Blockers, "\n"), tc.blocker) {
				t.Fatalf("unexpected report: %+v, %v", got, err)
			}
		})
	}
}
