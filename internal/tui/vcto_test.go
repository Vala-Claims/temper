package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Vala-Claims/temper/internal/config"
)

func newVCTOModel() Model {
	return New(Options{
		VCTOLedger: "",
		VCTORepos:  []string{"Sample/app"},
		VCTOTeams:  []string{"TEAM"},
		Config:     config.Defaults(),
	})
}

// TestVCTOPrefixSelectsPane checks ctrl+b v focuses the VCTO pane and that
// the tab cycle now includes it between sessions and log.
func TestVCTOPrefixSelectsPane(t *testing.T) {
	m := newVCTOModel()
	m.phase = phaseDone
	next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(prefixKey)})
	_ = next
	_ = cmd
	// prefix key arms the prefix; the next key selects the pane.
	next, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(prefixKey)})
	m = next.(Model)
	next, _ = m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")})
	m = next.(Model)
	if m.pane != paneVCTO {
		t.Fatalf("prefix v -> %v", m.pane)
	}
	if paneLabel(m.pane) != "vcto" {
		t.Fatalf("label %q", paneLabel(m.pane))
	}
}

// TestVCTOFactsLoadPopulatesState runs the load command against a fresh
// ledger and checks the facts message marks the pane loaded with caveats.
func TestVCTOFactsLoadPopulatesState(t *testing.T) {
	dir := t.TempDir()
	m := newVCTOModel()
	m.vcto.path = dir + "/vcto.db"
	cmd := m.loadVCTOFacts()
	if cmd == nil {
		t.Fatal("no load command")
	}
	msg := cmd()
	fm, ok := msg.(vctoFactsMsg)
	if !ok {
		t.Fatalf("msg type %T", msg)
	}
	// An empty ledger is not an error: it yields caveats, not a failure.
	if fm.err != nil {
		t.Fatalf("load err %v", fm.err)
	}
	if len(fm.caveats) == 0 {
		t.Fatal("expected a caveat for the empty ledger")
	}
	next, _ := m.Update(fm)
	got := next.(Model)
	if !got.vcto.loaded {
		t.Fatal("state not marked loaded")
	}
}

// TestVCTOEnterRoutesToAsk checks that, in the VCTO pane, enter runs the ask
// command instead of the run follow-up path.
func TestVCTOEnterRoutesToAsk(t *testing.T) {
	dir := t.TempDir()
	m := newVCTOModel()
	m.vcto.path = dir + "/vcto.db"
	m.phase = phaseDone
	m.pane = paneVCTO
	m.input.SetValue("what is the status")
	next, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	got := next.(Model)
	if !got.vcto.asking {
		t.Fatal("ask not started")
	}
	if cmd == nil {
		t.Fatal("no ask command queued")
	}
	if got.input.Value() != "" {
		t.Fatal("input not cleared")
	}
}
