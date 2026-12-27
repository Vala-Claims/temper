package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/vcto"
	tea "github.com/charmbracelet/bubbletea"
)

func diffEvent(seq uint64, data map[string]any) event.Event {
	raw, _ := json.Marshal(data)
	return event.Event{Sequence: seq, Type: event.ToolRequested, Data: raw}
}

const sampleDiff = "diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1,2 +1,2 @@\n-old\n+new\n"

func TestEventDiffExtraction(t *testing.T) {
	cases := []struct {
		name string
		ev   event.Event
		want string // substring of expected diff; "" means no diff
	}{
		{"patch args object", diffEvent(3, map[string]any{"tool": "patch", "args": map[string]any{"diff": sampleDiff}}), sampleDiff[:12]},
		{"patch args json string", diffEvent(4, map[string]any{"tool": "patch", "args": `{"diff":"` + strings.ReplaceAll(strings.ReplaceAll(sampleDiff, `\`, `\\`), `"`, `\"`) + `}`}), ""},
		{"git diff output", event.Event{Sequence: 5, Type: event.ToolCompleted, Data: mustJSON(map[string]any{"tool": "git", "output": sampleDiff})}, "diff --git"},
		{"plain output", event.Event{Sequence: 6, Type: event.ToolCompleted, Data: mustJSON(map[string]any{"tool": "shell", "output": "hello\nworld"})}, ""},
		{"patch without diff", diffEvent(7, map[string]any{"tool": "patch", "args": map[string]any{"path": "x.go"}}), ""},
		{"no data", event.Event{Sequence: 8, Type: event.ToolRequested}, ""},
	}
	for _, tc := range cases {
		_, diff, ok := eventDiff(tc.ev)
		if tc.want == "" {
			// The JSON-string args case carries an escaped diff; check separately.
			if tc.name == "patch args json string" {
				if !ok || !strings.Contains(diff, "@@ -1,2 +1,2 @@") {
					t.Fatalf("%s: ok=%v diff=%q", tc.name, ok, diff)
				}
				continue
			}
			if ok {
				t.Fatalf("%s: unexpected diff %q", tc.name, diff)
			}
			continue
		}
		if !ok || !strings.Contains(diff, tc.want) {
			t.Fatalf("%s: ok=%v diff=%q", tc.name, ok, diff)
		}
	}
}

func mustJSON(v map[string]any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func TestDiffOverlayKeys(t *testing.T) {
	m := New(Options{})
	m.phase = phaseRunning
	m.width, m.height = 100, 30
	m.input.Blur()
	m.hub = &run.Hub{}
	send := func(msg tea.KeyMsg) {
		next, _ := m.handleKey(msg)
		mm, ok := next.(Model)
		if !ok {
			t.Fatalf("handleKey returned %T", next)
		}
		m = mm
	}
	// No events yet: `d` explains instead of opening an empty overlay.
	send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if m.overlay == overlayDiff {
		t.Fatal("d opened an overlay with no diffs")
	}
	if m.hint == "" {
		t.Fatal("d with no diffs gave no hint")
	}
	// Seed the snapshot list openDiff would capture and drive the overlay.
	m.diffList = []event.Event{
		diffEvent(3, map[string]any{"tool": "patch", "args": map[string]any{"diff": sampleDiff}}),
		diffEvent(9, map[string]any{"tool": "patch", "args": map[string]any{"diff": sampleDiff}}),
	}
	m.diffIdx = 1
	m.overlay = overlayDiff
	if view := m.View(); !strings.Contains(stripANSI(view), "diff 2/2") {
		t.Fatalf("overlay view missing counter:\n%s", stripANSI(view))
	}
	send(tea.KeyMsg{Type: tea.KeyUp})
	if m.diffIdx != 0 {
		t.Fatalf("up did not step back: idx=%d", m.diffIdx)
	}
	send(tea.KeyMsg{Type: tea.KeyDown})
	send(tea.KeyMsg{Type: tea.KeyDown}) // clamps at the latest
	if m.diffIdx != 1 {
		t.Fatalf("down did not clamp at latest: idx=%d", m.diffIdx)
	}
	send(tea.KeyMsg{Type: tea.KeyEsc})
	if m.overlay != overlayNone {
		t.Fatalf("esc did not close diff overlay: %v", m.overlay)
	}
}

func TestRenderVCTORecentMerges(t *testing.T) {
	s := vctoState{loaded: true, facts: vcto.AskFacts{
		Repo: "demo/api",
		RecentMerges: []vcto.AutomationMerge{
			{Repo: "Vala-Claims/vala", PR: 4572, MergeCommit: "abc", At: time.Date(2026, 12, 27, 1, 24, 0, 0, time.UTC)},
		},
	}}
	out := stripANSI(renderVCTO(s, 100))
	if !strings.Contains(out, "recent merges") || !strings.Contains(out, "Vala-Claims/vala#4572") {
		t.Fatalf("vcto pane missing recent merges:\n%s", out)
	}
}
