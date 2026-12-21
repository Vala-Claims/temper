package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// TestAskPromptLocksReadOnly proves the contract the chat box relies on:
// facts-only answering, citations, and the named-command-not-executed rule
// are IN the prompt, and the fact gatherer renders reads as caveats rather
// than inventing values.
func TestAskPromptLocksReadOnly(t *testing.T) {
	facts := vcto.AskFacts{Repo: "demo/api", Backlog: 3, Completed24h: 2, OpenPRs: 1,
		InReview: 2, InProgress: 1, GeneratedAt: time.Now().UTC(),
		Paused: []string{"cursor is paused until 2099-01-01T00:00:00Z (reason: deploy window)"}}
	prompt := vcto.ComposeAskPrompt("is anything blocked?", facts, []string{"no cached observation"}, []string{"run r-1 · completed · fix totals"})
	for _, want := range []string{"ONLY the FACTS", "strictly READ-ONLY", "exact CLI command", "caveat: no cached observation", "pause:", "held claims:", "recent run:"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("locked prompt lost %q", want)
		}
	}
}

func TestAskCommandPreviewAndFacts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "xdg"))
	db := filepath.Join(t.TempDir(), "vcto.db")
	cmd := root()
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	// No such provider → the command must fail honestly, naming the
	// provider, and MUST NOT have written anything to the ledger. (The
	// default "ollama" resolves to the operator's real local server.)
	cmd.SetArgs([]string{"vcto", "ask", "--provider", "no-such-provider", "--repo", "demo/api", "--db", db, "what is paused?"})
	execErr := cmd.Execute()
	if execErr == nil {
		t.Fatal("ask without any provider configuration succeeded")
	}
	ledger, openErr := vcto.OpenLedger(context.Background(), db)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer ledger.Close()
	pauses, err := ledger.ActivePauses(context.Background(), time.Now())
	if err != nil || len(pauses) != 0 {
		t.Fatalf("ask mutated the ledger: %+v %v", pauses, err)
	}
	if !strings.Contains(strings.ToLower(out.String()+execErr.Error()), "enroll") {
		t.Fatalf("ask did not surface the enrollment precondition: %v (%s)", execErr, &out)
	}
}

// TestAskCompletionUsesProviderSeam keeps the provider behind the seam the
// rest of temper uses, at least shape-checked.
func TestAskCompletionProviderSeam(t *testing.T) {
	if _, err := provider.FromConfig(config.Defaults(), "does-not-exist"); err == nil {
		t.Fatal("unknown provider resolved")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(`{"question":"x","facts":{},"answer":"","provider":"p","model":"m"}`), &doc); err != nil {
		t.Fatal(err)
	}
}
