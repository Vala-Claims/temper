package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestParseGitPorcelain(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want gitStatus
		line string
	}{
		{"clean", "## main...origin/main\n", gitStatus{Branch: "main"}, "git main"},
		{"dirty staged ahead behind", "## feat/x...origin/feat/x [ahead 2, behind 1]\nM  staged.go\n M unstaged.go\n?? new.go\n",
			gitStatus{Branch: "feat/x", Dirty: 3, Staged: 1, Ahead: 2, Behind: 1}, "git feat/x · 3 dirty (1 staged) ↑2 ↓1"},
		{"no commits yet", "## No commits yet on main\n?? a.go\n", gitStatus{Branch: "main", Dirty: 1}, "git main · 1 dirty"},
		{"detached", "## HEAD (no branch)\n", gitStatus{Branch: "(detached)"}, "git (detached)"},
		{"empty", "", gitStatus{}, ""},
		{"branch line not first", " M x.go\n## main...origin/main [ahead 1]\n", gitStatus{Branch: "main", Dirty: 1, Ahead: 1}, "git main · 1 dirty ↑1"},
	}
	for _, tc := range cases {
		got := parseGitPorcelain(tc.out)
		if got != tc.want {
			t.Fatalf("%s: got %+v want %+v", tc.name, got, tc.want)
		}
		if line := got.gitLine(); line != tc.line {
			t.Fatalf("%s: line %q want %q", tc.name, line, tc.line)
		}
	}
}

func TestFooterGitLine(t *testing.T) {
	m := New(Options{})
	if out := stripANSI(m.footer(Snapshot{})); strings.Contains(out, "dirty") {
		t.Fatalf("unloaded footer shows git line:\n%s", out)
	}
	m.gitLoaded = true
	m.gitStatus = gitStatus{Branch: "main", Dirty: 3, Staged: 1, Ahead: 2}
	out := stripANSI(m.footer(Snapshot{}))
	if !strings.Contains(out, "git main · 3 dirty (1 staged) ↑2") {
		t.Fatalf("loaded footer missing git line:\n%s", out)
	}
}

func TestNoteDone(t *testing.T) {
	var m Model
	running := Snapshot{Done: false}
	doneOK := Snapshot{Done: true, State: "completed", Verified: true}
	doneUnverified := Snapshot{Done: true, State: "completed"}
	doneFail := Snapshot{Done: true, State: "failed"}
	if m.noteDone(running) {
		t.Fatal("not-done fired")
	}
	if !m.noteDone(doneOK) {
		t.Fatal("running→done did not fire")
	}
	if m.hint != "run complete" {
		t.Fatalf("hint %q", m.hint)
	}
	if m.noteDone(doneOK) {
		t.Fatal("repeat done fired again")
	}
	if m.noteDone(running) {
		t.Fatal("re-armed not-done fired")
	}
	if !m.noteDone(doneFail) {
		t.Fatal("second run failed did not fire")
	}
	if m.hint != "run failed — see log" {
		t.Fatalf("hint %q", m.hint)
	}
	if out := stripANSI(m.footer(Snapshot{})); !strings.Contains(out, "run failed — see log") {
		t.Fatalf("footer missing done notice:\n%s", out)
	}
	var m2 Model
	_ = m2.noteDone(running)
	if !m2.noteDone(doneUnverified) {
		t.Fatal("unverified done did not fire")
	}
	if m2.hint != "run complete — unverified (no evaluator passed)" {
		t.Fatalf("unverified hint %q", m2.hint)
	}
	// Attaching to an already-finished run never bells.
	var attached Model
	if attached.noteDone(doneOK) {
		t.Fatal("attach to finished run fired")
	}
}

func TestNoteRecovery(t *testing.T) {
	var m Model
	pending := Snapshot{PendingRecovery: "rung-2"}
	clear := Snapshot{}
	if m.noteRecovery(clear) {
		t.Fatal("empty pending fired")
	}
	if !m.noteRecovery(pending) {
		t.Fatal("empty→set did not fire")
	}
	if m.noteRecovery(pending) {
		t.Fatal("still-pending fired again")
	}
	if m.noteRecovery(clear) {
		t.Fatal("clearing fired")
	}
	if !m.noteRecovery(pending) {
		t.Fatal("new pending episode did not fire")
	}
}

func TestBareModeKey(t *testing.T) {
	calls := 0
	m := New(Options{OnMode: func() string { calls++; return "auto" }})
	m.phase = phaseRunning
	m.input.Blur()
	send := func(msg tea.KeyMsg) {
		next, _ := m.handleKey(msg)
		mm, ok := next.(Model)
		if !ok {
			t.Fatalf("handleKey returned %T", next)
		}
		m = mm
	}
	send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if calls != 1 || m.hint != "reflex auto" {
		t.Fatalf("bare a: calls=%d hint=%q", calls, m.hint)
	}
	// With the input focused, `a` types instead of toggling.
	m.input.Focus()
	send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if calls != 1 {
		t.Fatalf("focused a toggled mode: calls=%d", calls)
	}
}
