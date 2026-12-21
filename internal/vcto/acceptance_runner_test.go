package vcto

import (
	"strings"
	"testing"
)

func TestReadAcceptanceResultsNativeShape(t *testing.T) {
	body := `{"runner":"bme-runner","synthetic_fixture":"demo-account","evidence_url":"https://artifacts.example.test","results":[{"criterion":"login","status":"pass","evidence":"https://artifacts.example.test/login"}]}`
	got, err := ReadAcceptanceResults(strings.NewReader(body))
	if err != nil {
		t.Fatalf("ReadAcceptanceResults: %v", err)
	}
	if got.Runner != "bme-runner" || len(got.Results) != 1 || got.Results[0].Criterion != "login" {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestReadAcceptanceResultsNativeRejectsBadStatus(t *testing.T) {
	body := `{"runner":"r","synthetic_fixture":"f","results":[{"criterion":"login","status":"maybe"}]}`
	if _, err := ReadAcceptanceResults(strings.NewReader(body)); err == nil || !strings.Contains(err.Error(), "unsupported status") {
		t.Fatalf("expected status error, got %v", err)
	}
}

func TestReadAcceptanceResultsPlaywrightShape(t *testing.T) {
	body := `{
		"suites":[
			{"title":"smoke","specs":[
				{"title":"login works","tests":[{"status":"passed"}]},
				{"title":"logout works","tests":[{"status":"failed"}]}
			],"suites":[
				{"title":"nested","specs":[
					{"title":"profile loads","tests":[{"status":"timedOut"}]}
				]}
			]}
		],
		"stats":{"startTime":"2026-11-20T23:00:00.000Z","endTime":"2026-11-20T23:05:00.000Z"}
	}`
	got, err := ReadAcceptanceResults(strings.NewReader(body))
	if err != nil {
		t.Fatalf("ReadAcceptanceResults: %v", err)
	}
	if len(got.Results) != 3 {
		t.Fatalf("expected 3 results, got %d", len(got.Results))
	}
	byCriterion := map[string]string{}
	for _, r := range got.Results {
		byCriterion[r.Criterion] = r.Status
	}
	if byCriterion["login-works"] != "pass" || byCriterion["logout-works"] != "fail" || byCriterion["profile-loads"] != "fail" {
		t.Fatalf("unexpected mapping: %+v", byCriterion)
	}
	if got.StartedAt == "" || got.Finished == "" {
		t.Fatalf("stats should be captured: %+v", got)
	}
}

func TestReadAcceptanceResultsPlaywrightRejectsSkipped(t *testing.T) {
	body := `{"suites":[{"specs":[{"title":"login works","tests":[{"status":"skipped"}]}]}]}`
	if _, err := ReadAcceptanceResults(strings.NewReader(body)); err == nil || !strings.Contains(err.Error(), "skipped") {
		t.Fatalf("expected skipped rejection, got %v", err)
	}
}

func TestReadAcceptanceResultsRejectsUnrecognized(t *testing.T) {
	for _, body := range []string{
		`{"suites":[]}`,
		`{"suites":[{"specs":[]}]}`,
		`{"suites":[{"specs":[{"title":"x","tests":[]}]}]}`,
		`{"suites":[{"specs":[{"title":"dup","tests":[{"status":"passed"}]},{"title":"dup","tests":[{"status":"passed"}]}]}]}`,
	} {
		if _, err := ReadAcceptanceResults(strings.NewReader(body)); err == nil {
			t.Fatalf("expected error for %s", body)
		}
	}
}

// TestAcceptanceResultsFeedAssemble proves the runner's normalized output
// round-trips into the bundle assemble path without further transformation.
func TestAcceptanceResultsFeedAssemble(t *testing.T) {
	body := `{"runner":"bme","synthetic_fixture":"acc","evidence_url":"https://artifacts.example.test/acc","results":[{"criterion":"login-works","status":"pass","evidence":"https://artifacts.example.test/acc/login"}]}`
	got, err := ReadAcceptanceResults(strings.NewReader(body))
	if err != nil {
		t.Fatalf("ReadAcceptanceResults: %v", err)
	}
	in := validAssembleInput()
	in.Run.Runner = got.Runner
	in.Run.Fixture = got.Fixture
	in.Changes[0].Criteria = []string{got.Results[0].Criterion}
	in.Run.Results = got.Results
	if _, err := AssembleBundle(in); err != nil {
		t.Fatalf("assembled bundle rejected normalized results: %v", err)
	}
}

func TestNormalizeCriterionID(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"login works", "login-works"},
		{"  spaced   out  ", "spaced-out"},
		{"already-normalized", "already-normalized"},
		{"Title Case!", "title-case"},
		{"mixed/URL#chars", "mixed-url-chars"},
	} {
		if got := normalizeCriterionID(tc.in); got != tc.want {
			t.Fatalf("normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
