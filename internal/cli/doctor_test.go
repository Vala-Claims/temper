package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/provider"
)

// doctorFixes uses exec.LookPath, so isolate provider tests from installed agents.
func withDoctorHarness(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "omp"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

func TestDoctorFixesNamesEachOutstandingItem(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	status := provider.Status{Candidates: []provider.Candidate{
		{ID: "ollama-cloud", Usable: false, Reason: "missing OLLAMA_API_KEY", Hint: "OLLAMA_API_KEY"},
		{ID: "ollama", Usable: false, Reason: "not reachable", Hint: "start the Ollama daemon on :11434"},
	}}
	rep := doctorReport{
		Connectors: []connectorStatusEntry{
			{Name: "slack", Connected: false, Reason: "no token in store"},
			{Name: "linear", Connected: true},
		},
		GH: doctorGH{Found: false},
	}
	fixes := doctorFixes(status, rep)
	joined := strings.Join(fixes, "\n")
	for _, want := range []string{
		"ollama-cloud: missing OLLAMA_API_KEY — OLLAMA_API_KEY",
		"ollama: not reachable — start the Ollama daemon on :11434",
		"slack: no token in store",
		"gh: install the GitHub CLI",
		"harnesses: none found",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("fixes missing %q: %v", want, fixes)
		}
	}
	if strings.Contains(joined, "linear:") {
		t.Fatalf("connected connector should not appear: %v", fixes)
	}
}

func TestDoctorFixesSkipsDumpWhenProviderUsable(t *testing.T) {
	withDoctorHarness(t)
	status := provider.Status{Candidates: []provider.Candidate{
		{ID: "ollama", Usable: true, Reason: "local daemon"},
		{ID: "anthropic", Usable: false, Reason: "missing ANTHROPIC_API_KEY"},
	}}
	fixes := doctorFixes(status, doctorReport{GH: doctorGH{Found: true}})
	if len(fixes) != 0 {
		t.Fatalf("a usable provider should suppress the per-candidate dump: %v", fixes)
	}
}

func TestDoctorFixesDeduplicates(t *testing.T) {
	withDoctorHarness(t)
	status := provider.Status{Candidates: []provider.Candidate{
		{ID: "a", Reason: "same"},
		{ID: "b", Reason: "same"},
	}}
	fixes := doctorFixes(status, doctorReport{GH: doctorGH{Found: true}})
	if len(fixes) != 2 {
		t.Fatalf("want one per distinct id, got %v", fixes)
	}
}

func TestParseGHVersion(t *testing.T) {
	for _, tc := range []struct {
		in                  string
		major, minor, patch int
		wantOK              bool
		tooOld              bool
	}{
		{"gh version 2.108.0 (2026-01-01)", 2, 108, 0, true, false},
		{"gh version 2.47.0", 2, 47, 0, true, false},
		{"gh version 2.46.9 (2024-01-01)", 2, 46, 9, true, true},
		{"gh version 1.9.3", 1, 9, 3, true, true},
		{"no version here", 0, 0, 0, false, true},
	} {
		maj, min, pat, ok := parseGHVersion(tc.in)
		if maj != tc.major || min != tc.minor || pat != tc.patch || ok != tc.wantOK {
			t.Fatalf("parseGHVersion(%q) = %d.%d.%d,%v want %d.%d.%d,%v", tc.in, maj, min, pat, ok, tc.major, tc.minor, tc.patch, tc.wantOK)
		}
		if got := ghVersionTooOld(tc.in); got != tc.tooOld {
			t.Fatalf("ghVersionTooOld(%q) = %v want %v", tc.in, got, tc.tooOld)
		}
	}
}

func TestDoctorFixesVCTOSurface(t *testing.T) {
	withDoctorHarness(t)
	status := provider.Status{Candidates: []provider.Candidate{{ID: "ollama", Usable: true}}}
	rep := doctorReport{
		GH: doctorGH{Found: true, Version: "gh version 2.40.0", TooOld: true},
		Services: []doctorService{
			{Unit: "temper-pr-merge.timer", State: "missing"},
			{Unit: "temper-pr-comment-fix.timer", State: "inactive"}, // oneshot between runs: reported, never a fix
			{Unit: "temper-conductor.timer", State: "failed"},
			{Unit: "temper-triage.timer", State: "unsupported"},
		},
		Policies: []doctorPolicy{
			{Name: "pr-merge.json", Found: true, Valid: false, Error: "bad json"},
			{Name: "workers.json", Found: true, Valid: true},
			{Name: "pr-fix.json", Found: false},
		},
		Workers: &doctorWorkers{Count: 2, Ready: 0},
	}
	joined := strings.Join(doctorFixes(status, rep), "\n")
	for _, want := range []string{
		"gh: gh version 2.40.0 is older than the required 2.47.0",
		"service temper-pr-merge.timer: missing",
		"service temper-conductor.timer: failed",
		"policy pr-merge.json: invalid JSON (bad json)",
		"workers: no ready worker inside its validity window",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("fixes missing %q: %v", want, joined)
		}
	}
	if strings.Contains(joined, "temper-pr-comment-fix.timer") || strings.Contains(joined, "temper-triage.timer") {
		t.Fatalf("inactive/unsupported services must not be fixes: %v", joined)
	}
}

func TestDoctorPoliciesAndWorkers(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pr-review-policy.json"), []byte(`{"max_concurrent":4}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pr-merge.json"), []byte(`{broken`), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	fresh := now.Add(-time.Minute).Format(time.RFC3339)
	stale := now.Add(-2 * time.Hour).Format(time.RFC3339)
	inv := fmt.Sprintf(`{"workers":[{"id":"w1","agent":"omp","health":"ready","observed_at":%q,"valid_for_seconds":1800},{"id":"w2","agent":"omp","health":"ready","observed_at":%q,"valid_for_seconds":1800}]}`, fresh, stale)
	if err := os.WriteFile(filepath.Join(dir, "workers.json"), []byte(inv), 0o644); err != nil {
		t.Fatal(err)
	}

	policies := doctorPolicies(dir)
	byName := map[string]doctorPolicy{}
	for _, p := range policies {
		byName[p.Name] = p
	}
	if p := byName["pr-review-policy.json"]; !p.Found || !p.Valid || p.MaxConcurrent != 4 {
		t.Fatalf("review policy = %+v", p)
	}
	if p := byName["pr-merge.json"]; !p.Found || p.Valid || p.Error == "" {
		t.Fatalf("broken policy = %+v", p)
	}
	if p := byName["pr-fix.json"]; p.Found {
		t.Fatalf("missing policy must report found=false: %+v", p)
	}

	w := summarizeDoctorWorkers(dir, now)
	if w == nil || w.Count != 2 || w.Ready != 1 {
		t.Fatalf("workers = %+v want count 2 ready 1 (fresh only)", w)
	}
	if got := summarizeDoctorWorkers(t.TempDir(), now); got != nil {
		t.Fatalf("missing workers.json must be nil, got %+v", got)
	}
}

func TestFirstLine(t *testing.T) {
	if got := firstLine("gh version 1.2.3 (2026-01-01)\n\nsecond"); got != "gh version 1.2.3 (2026-01-01)" {
		t.Fatalf("firstLine = %q", got)
	}
	if got := firstLine("  solo  "); got != "solo" {
		t.Fatalf("firstLine trim = %q", got)
	}
}

func TestDoctorFixesEvaluator(t *testing.T) {
	withDoctorHarness(t)
	status := provider.Status{Candidates: []provider.Candidate{{ID: "ollama", Usable: true}}}
	rep := doctorReport{GH: doctorGH{Found: true, Version: "gh version 2.47.0"},
		Evaluator: &doctorEvaluator{Suggestion: "go test ./..."}}
	joined := strings.Join(doctorFixes(status, rep), "\n")
	if !strings.Contains(joined, "evaluator: no test or compile command") || !strings.Contains(joined, `go test ./...`) {
		t.Fatalf("missing evaluator fix: %v", joined)
	}
	rep.Evaluator = &doctorEvaluator{Configured: true, Test: "go test ./..."}
	if strings.Contains(strings.Join(doctorFixes(status, rep), "\n"), "evaluator:") {
		t.Fatal("configured evaluator must not be a fix")
	}
}
