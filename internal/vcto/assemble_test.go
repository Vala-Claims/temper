package vcto

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validAssembleInput() AssembleInput {
	sha := strings.Repeat("a", 40)
	target := "api-production"
	obs := func(at time.Time) DeploymentObservation {
		return DeploymentObservation{Target: target, Revision: sha, At: at}
	}
	started := time.Date(2026, 11, 20, 23, 0, 0, 0, time.UTC)
	finished := started.Add(2 * time.Minute)
	return AssembleInput{
		Issue: "VAL-99",
		Changes: []AssembleChange{{
			Repo:     "demo/api",
			PR:       42,
			Target:   target,
			Revision: sha,
			Criteria: []string{"synthetic-read", "synthetic-write"},
		}},
		Run: AssembleRun{
			Runner:    "bme-runner",
			Fixture:   "demo-account",
			StartedAt: started,
			Finished:  finished,
			Before:    obs(started.Add(-30 * time.Second)),
			After:     obs(finished.Add(30 * time.Second)),
			Results: []AssembleResult{
				{Criterion: "synthetic-read", Status: "pass", Evidence: "https://artifacts.example.test/runs/42/read"},
				{Criterion: "synthetic-write", Status: "pass", Evidence: "https://artifacts.example.test/runs/42/write"},
			},
		},
		Manual: []string{},
	}
}

func TestAssembleBundleHappyPath(t *testing.T) {
	raw, err := AssembleBundle(validAssembleInput())
	if err != nil {
		t.Fatalf("AssembleBundle: %v", err)
	}
	// Round-trip the bundle back through the existing acceptance preview
	// so this test also acts as an integration guard: anything AssembleBundle
	// emits must satisfy ReadAcceptancePreview without blockers.
	report, err := ReadAcceptancePreview(bytes.NewReader(raw), time.Date(2026, 11, 20, 23, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ReadAcceptancePreview rejected an assembled bundle: %v\nbundle: %s", err, raw)
	}
	if !report.EvidenceComplete {
		t.Fatalf("assembled bundle must be evidence-complete, got blockers: %v", report.Blockers)
	}
	if report.Issue != "VAL-99" {
		t.Fatalf("expected VAL-99, got %q", report.Issue)
	}
}

func TestAssembleBundleRejectsBadInputs(t *testing.T) {
	type mutate func(*AssembleInput)
	for _, tc := range []struct {
		name string
		mut  mutate
		hint string
	}{
		{"bad issue", func(in *AssembleInput) { in.Issue = "not-a-ref" }, "Linear identifier"},
		{"no changes", func(in *AssembleInput) { in.Changes = nil }, "at least one change"},
		{"non-matching target", func(in *AssembleInput) { in.Changes[0].Target = "other" }, "does not match the run"},
		{"non-matching revision", func(in *AssembleInput) { in.Changes[0].Revision = strings.Repeat("c", 40) }, "does not match the observed deployed revision"},
		{"before after mismatch", func(in *AssembleInput) { in.Run.After.Revision = strings.Repeat("d", 40) }, "same deployed revision"},
		{"before after target mismatch", func(in *AssembleInput) { in.Run.After.Target = "other" }, "same stable target"},
		{"runner invalid", func(in *AssembleInput) { in.Run.Runner = "bad runner" }, "stable identifiers"},
		{"before after not bracket", func(in *AssembleInput) { in.Run.Before.At = in.Run.StartedAt.Add(1 * time.Minute) }, "bracket the run"},
		{"missing result", func(in *AssembleInput) { in.Run.Results = in.Run.Results[:1] }, "missing a result"},
		{"result extra", func(in *AssembleInput) {
			in.Run.Results = append(in.Run.Results, AssembleResult{Criterion: "nope", Status: "pass", Evidence: "https://x/y"})
		}, "unlisted criterion"},
		{"duplicate result", func(in *AssembleInput) {
			in.Run.Results = append(in.Run.Results, in.Run.Results[0])
		}, "duplicate result"},
		{"pass without evidence", func(in *AssembleInput) { in.Run.Results[0].Evidence = "" }, "HTTPS evidence URL"},
		{"invalid status", func(in *AssembleInput) { in.Run.Results[0].Status = "maybe" }, "unsupported status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := validAssembleInput()
			tc.mut(&in)
			_, err := AssembleBundle(in)
			if err == nil || !strings.Contains(err.Error(), tc.hint) {
				t.Fatalf("expected %q, got %v", tc.hint, err)
			}
		})
	}
}

func TestParseAssembleInputRejectsUnknownFields(t *testing.T) {
	bad := `{"issue":"VAL-1","changes":[],"run":{"runner":"r","synthetic_fixture":"f","started_at":"2026-11-20T23:00:00Z","finished_at":"2026-11-20T23:02:00Z","before":{"target":"t","revision":"` + strings.Repeat("a", 40) + `","at":"2026-11-20T22:59:30Z"},"after":{"target":"t","revision":"` + strings.Repeat("a", 40) + `","at":"2026-11-20T23:02:30Z"},"results":[]},"extra":true}`
	if _, err := ParseAssembleInput(strings.NewReader(bad)); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("expected unknown-field error, got %v", err)
	}
}

func TestAssembleBundleIsDeterministic(t *testing.T) {
	in := validAssembleInput()
	// Reverse the result + criterion order; AssembleBundle must sort them.
	in.Run.Results = []AssembleResult{in.Run.Results[1], in.Run.Results[0]}
	in.Changes[0].Criteria = []string{"synthetic-write", "synthetic-read"}
	raw, err := AssembleBundle(in)
	if err != nil {
		t.Fatalf("AssembleBundle: %v", err)
	}
	var round map[string]any
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatal(err)
	}
	crit := round["changes"].([]any)[0].(map[string]any)["criteria"].([]any)
	if crit[0].(string) != "synthetic-read" || crit[1].(string) != "synthetic-write" {
		t.Fatalf("criteria not sorted: %+v", crit)
	}
	results := round["runs"].([]any)[0].(map[string]any)["results"].([]any)
	if results[0].(map[string]any)["criterion"].(string) != "synthetic-read" {
		t.Fatalf("results not sorted: %+v", results)
	}
}

func TestWriteAssembledBundleEmitsTrailingNewline(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteAssembledBundle(&buf, validAssembleInput()); err != nil {
		t.Fatalf("WriteAssembledBundle: %v", err)
	}
	if !bytes.HasSuffix(buf.Bytes(), []byte("\n")) {
		t.Fatalf("expected trailing newline in output")
	}
}
