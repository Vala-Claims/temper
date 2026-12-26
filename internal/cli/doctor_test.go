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

func TestFirstLine(t *testing.T) {
	if got := firstLine("gh version 1.2.3 (2026-01-01)\n\nsecond"); got != "gh version 1.2.3 (2026-01-01)" {
		t.Fatalf("firstLine = %q", got)
	}
	if got := firstLine("  solo  "); got != "solo" {
		t.Fatalf("firstLine trim = %q", got)
	}
}
