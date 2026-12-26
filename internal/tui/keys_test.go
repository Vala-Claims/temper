package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func stripANSI(s string) string { return ansi.Strip(s) }

func TestRunFailedHeadline(t *testing.T) {
	data, _ := json.Marshal(map[string]any{"error": "hermes --version: signal: killed"})
	got := eventHeadline(event.Event{Type: event.RunFailed, Data: data})
	if !strings.Contains(got, "signal: killed") {
		t.Fatal(got)
	}
	body := eventBodyLines(event.Event{Type: event.RunFailed, Data: data}, 5, 80)
	if len(body) == 0 || !strings.Contains(body[0], "signal: killed") {
		t.Fatalf("%v", body)
	}
}

func TestPrefixCommand(t *testing.T) {
	if !isPrefixKey("ctrl+b") {
		t.Fatal("ctrl+b")
	}
	cmd, ok := prefixCommand("s")
	if !ok || cmd != "status" {
		t.Fatalf("%s %v", cmd, ok)
	}
	cmd, ok = prefixCommand("w")
	if !ok || cmd != "sessions" {
		t.Fatalf("w %s %v", cmd, ok)
	}
	if !typingPhase(phaseInput) {
		t.Fatal("input is typing")
	}
	if typingPhase(phaseRunning) {
		t.Fatal("running is not typing")
	}
}

func TestInputKeysNotCommands(t *testing.T) {
	m := New(Options{})
	m.phase = phaseInput
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	got := next.(Model)
	if got.overlay != overlayNone {
		t.Fatal("s should type, not open status")
	}
	if got.phase != phaseInput {
		t.Fatal("still input")
	}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyCtrlB})
	got = next.(Model)
	if !got.prefix {
		t.Fatal("prefix pending")
	}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	got = next.(Model)
	if got.prefix {
		t.Fatal("prefix consumed")
	}
	if got.overlay != overlayStatus {
		t.Fatal("ctrl+b s opens status")
	}
}

func TestTabTogglesPane(t *testing.T) {
	m := New(Options{})
	m.phase = phaseRunning
	m.ready = true
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	got := next.(Model)
	if got.pane != paneIO {
		t.Fatal("tab -> io")
	}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	got = next.(Model)
	if got.pane != paneSessions {
		t.Fatal("tab -> sessions")
	}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	got = next.(Model)
	if got.pane != paneVCTO {
		t.Fatal("tab -> vcto")
	}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyTab})
	got = next.(Model)
	if got.pane != paneLog {
		t.Fatal("tab -> log")
	}
}

func TestDoneEnterFollowsUp(t *testing.T) {
	var got string
	m := New(Options{
		Provider: "ollama",
		Model:    "qwen",
		OnFollow: func(text string) { got = text },
	})
	m.phase = phaseDone
	m.goal = "old"
	m.input.SetValue("try curl instead")
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	mod := next.(Model)
	if mod.phase != phaseRunning {
		t.Fatalf("phase %d", mod.phase)
	}
	if got != "try curl instead" {
		t.Fatalf("follow %q", got)
	}
	if mod.goal != "old" {
		t.Fatal("keep thread goal")
	}
}

func TestDoneEmptyEnterStays(t *testing.T) {
	m := New(Options{Provider: "ollama", Model: "qwen"})
	m.phase = phaseDone
	m.goal = "old"
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	got := next.(Model)
	if got.phase != phaseDone {
		t.Fatalf("phase %d", got.phase)
	}
	if got.goal != "old" {
		t.Fatal("keep thread")
	}
}

func TestDonePrefixNNewGoal(t *testing.T) {
	m := New(Options{Provider: "ollama", Model: "qwen"})
	m.phase = phaseDone
	m.goal = "old"
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlB})
	got := next.(Model)
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	got = next.(Model)
	if got.phase != phaseInput {
		t.Fatalf("phase %d", got.phase)
	}
	if got.goal != "" {
		t.Fatal("goal cleared")
	}
	if got.provider != "ollama" || got.model != "qwen" {
		t.Fatal("keep provider/model")
	}
}

func TestRenderModelIO(t *testing.T) {
	data, _ := json.Marshal(map[string]any{"content": "folder has a README", "tool_calls": 0})
	s := renderModelIO(run.Snapshot{
		Goal:   "what is here",
		Events: []event.Event{{Type: event.ModelCompleted, Data: data}},
	}, 80, "")
	plain := stripANSI(s)
	if !strings.Contains(plain, "you") || !strings.Contains(plain, "what is") || !strings.Contains(plain, "here") || !strings.Contains(plain, "README") {
		t.Fatal(plain)
	}
	follow, _ := json.Marshal(map[string]any{"text": "now list files"})
	s = renderModelIO(run.Snapshot{
		Goal: "what is here",
		Events: []event.Event{
			{Type: event.ModelCompleted, Data: data},
			{Type: event.UserMessage, Data: follow},
		},
	}, 80, "")
	if !strings.Contains(stripANSI(s), "now list files") {
		t.Fatal(stripANSI(s))
	}
}

func tallSnap() run.Snapshot {
	evs := make([]event.Event, 40)
	for i := range evs {
		data, _ := json.Marshal(map[string]any{"tool": "shell", "args": fmt.Sprintf(`{"command":"step %d"}`, i)})
		evs[i] = event.Event{Sequence: uint64(i + 1), Type: event.ToolRequested, Data: data}
	}
	return run.Snapshot{Events: evs, Goal: "tall"}
}

func readyPane(t *testing.T, phase phase) Model {
	t.Helper()
	m := New(Options{})
	m.phase = phase
	m.ready = true
	m.follow = true
	m.vp = viewport.New(40, 5)
	m.refreshPane(tallSnap())
	return m
}

func TestPaneFollowsBottom(t *testing.T) {
	m := readyPane(t, phaseRunning)
	if !m.vp.AtBottom() {
		t.Fatal("follow should pin to latest")
	}
	if !m.follow {
		t.Fatal("follow on")
	}
}

func TestScrollUpUnpinsFollow(t *testing.T) {
	m := readyPane(t, phaseRunning)
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyUp})
	got := next.(Model)
	if got.follow {
		t.Fatal("scroll up should unpin follow")
	}
	if got.vp.AtBottom() {
		t.Fatal("should not be at bottom")
	}
	got.refreshPane(tallSnap())
	if got.vp.AtBottom() {
		t.Fatal("refresh must not steal scroll")
	}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyEnd})
	got = next.(Model)
	if !got.follow || !got.vp.AtBottom() {
		t.Fatal("end should jump to latest and follow")
	}
}

func TestDoneArrowsScrollNotType(t *testing.T) {
	m := readyPane(t, phaseDone)
	m.input.SetValue("hello")
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyUp})
	got := next.(Model)
	if got.input.Value() != "hello" {
		t.Fatalf("arrow should not edit reply: %q", got.input.Value())
	}
	if got.follow {
		t.Fatal("up should unpin")
	}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	got = next.(Model)
	if !strings.Contains(got.input.Value(), "x") {
		t.Fatalf("letters still type: %q", got.input.Value())
	}
}

func TestWrapWordsKeepsAllWords(t *testing.T) {
	long := "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu"
	lines := wrapWords(long, 20)
	joined := strings.Join(lines, " ")
	for _, w := range strings.Fields(long) {
		if !strings.Contains(joined, w) {
			t.Fatalf("missing %q in %q", w, joined)
		}
	}
	for _, line := range lines {
		if lipgloss.Width(line) > 20 {
			t.Fatalf("line %q is %d cells", line, lipgloss.Width(line))
		}
	}
}

func TestPaneInnerWidthAccountsForFrame(t *testing.T) {
	vp := viewport.New(40, 8)
	vp.Style = vpStyle
	inner := paneInnerWidth(vp)
	if inner >= 40 {
		t.Fatalf("inner %d should be smaller than viewport width", inner)
	}
	if inner < 8 {
		t.Fatalf("inner %d", inner)
	}
}

func TestChatWaitingLine(t *testing.T) {
	s := renderModelIO(run.Snapshot{Goal: "hi"}, 40, "⠋  ✦  composing")
	if !strings.Contains(s, "composing") || !strings.Contains(s, "model") {
		t.Fatal(s)
	}
}

func TestMarkdownHeadingSurvives(t *testing.T) {
	data, _ := json.Marshal(map[string]any{"content": "## Hello\n\nThis is **bold** copy.", "tool_calls": 0})
	s := renderModelIO(run.Snapshot{
		Events: []event.Event{{Type: event.ModelCompleted, Data: data}},
	}, 60, "")
	plain := stripANSI(s)
	if !strings.Contains(plain, "Hello") || !strings.Contains(plain, "bold") {
		t.Fatal(plain)
	}
}

func TestExternalSkipsPickers(t *testing.T) {
	started := false
	m := New(Options{
		Agent: "hermes",
		OnStart: func(goal, provider, model string, attach AttachSpec) {
			started = true
			if goal != "" || provider != "" || model != "" || !attach.Spawn {
				t.Fatalf("sidecar start %q %q %q %+v", goal, provider, model, attach)
			}
		},
		ListSessions: func(string) ([]agent.SessionPick, error) { return nil, nil },
	})
	next, _ := m.Update(splashDone{})
	got := next.(Model)
	next, _ = got.Update(sessionPicksMsg{})
	got = next.(Model)
	if got.phase != phaseRunning {
		t.Fatalf("phase %d", got.phase)
	}
	if !started {
		t.Fatal("should start without pickers")
	}
}

func TestToggleModeAndApprove(t *testing.T) {
	var mode string
	approved := false
	m := New(Options{
		Agent: "hermes",
		OnMode: func() string {
			mode = "auto"
			return mode
		},
		OnApprove: func() { approved = true },
	})
	m.phase = phaseRunning
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlB})
	got := next.(Model)
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	got = next.(Model)
	if mode != "auto" {
		t.Fatal("ctrl+b a toggles mode")
	}
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyCtrlB})
	got = next.(Model)
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	_ = next.(Model)
	if !approved {
		t.Fatal("ctrl+b y approve")
	}
}

func TestPickerJK(t *testing.T) {
	m := New(Options{})
	m.phase = phasePickProvider
	m.items = []pickItem{{ID: "a", Title: "a", Usable: true}, {ID: "b", Title: "b", Usable: true}}
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	got := next.(Model)
	if got.cursor != 1 {
		t.Fatalf("cursor %d", got.cursor)
	}
}

func TestCursorAutoAttachesOne(t *testing.T) {
	var got AttachSpec
	m := New(Options{
		Agent:   "cursor",
		OnStart: func(_, _, _ string, attach AttachSpec) { got = attach },
	})
	next, _ := m.Update(sessionPicksMsg{Picks: []agent.SessionPick{{
		Agent: "cursor", SessionID: "abc", Workspace: "/Users/user/p/temper", Label: "temper",
	}}})
	gotM := next.(Model)
	if gotM.phase != phaseRunning {
		t.Fatalf("phase %d", gotM.phase)
	}
	if len(got.Targets) != 1 || got.Targets[0].SessionID != "abc" || got.Targets[0].Workspace != "/Users/user/p/temper" {
		t.Fatalf("attached %+v", got.Targets)
	}
}

func TestCursorPickerAttachAll(t *testing.T) {
	var got AttachSpec
	m := New(Options{
		Agent:   "cursor",
		OnStart: func(_, _, _ string, attach AttachSpec) { got = attach },
	})
	next, _ := m.Update(sessionPicksMsg{Picks: []agent.SessionPick{
		{Agent: "cursor", SessionID: "a", Workspace: "/t", Label: "temper"},
		{Agent: "cursor", SessionID: "b", Workspace: "/v", Label: "vala"},
	}})
	gotM := next.(Model)
	if gotM.phase != phasePickSession {
		t.Fatalf("phase %d", gotM.phase)
	}
	if gotM.items[0].ID != attachAllID {
		t.Fatalf("items %+v", gotM.items)
	}
	gotM.cursor = 0
	next, _ = gotM.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	gotM = next.(Model)
	if gotM.phase != phaseRunning || len(got.Targets) != 2 {
		t.Fatalf("phase %d targets %+v", gotM.phase, got.Targets)
	}
}

func TestPrefixWSessionsPane(t *testing.T) {
	m := New(Options{})
	m.phase = phaseRunning
	m.ready = true
	next, _ := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlB})
	got := next.(Model)
	next, _ = got.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}})
	got = next.(Model)
	if got.pane != paneSessions {
		t.Fatal("ctrl+b w -> sessions")
	}
}

func TestRenderSessions(t *testing.T) {
	s := renderSessions(run.Snapshot{
		FocusSession: "b",
		Sessions: []run.BoundSession{
			{Agent: "cursor", Session: "a", Label: "temper", Preview: "fix tests", Attach: "ide-transcripts", Workspace: "/t"},
			{Agent: "hermes", Session: "b", Label: "vala", Attach: "session+logs", Workspace: "/v", Focus: true},
		},
	}, 80)
	plain := stripANSI(s)
	if !strings.Contains(plain, "2 connected") || !strings.Contains(plain, "temper") || !strings.Contains(plain, "hermes") {
		t.Fatal(plain)
	}
}

func TestPRHeadlines(t *testing.T) {
	data, _ := json.Marshal(map[string]any{"number": float64(12), "state": "merged", "title": "ship it"})
	got := eventHeadline(event.Event{Type: event.PRMerged, Data: data})
	if !strings.Contains(got, "#12") || !strings.Contains(got, "merged") {
		t.Fatal(got)
	}
	data, _ = json.Marshal(map[string]any{"number": float64(12), "review": "request-changes", "body": "nit: rename x"})
	got = eventHeadline(event.Event{Type: event.ReviewCommented, Data: data})
	if !strings.Contains(got, "review:request-changes") {
		t.Fatal(got)
	}
	body := eventBodyLines(event.Event{Type: event.ReviewCommented, Data: data}, 5, 80)
	if len(body) == 0 || !strings.Contains(body[0], "nit: rename x") {
		t.Fatalf("%v", body)
	}
	data, _ = json.Marshal(map[string]any{"number": float64(12), "verdict": "failing"})
	got = eventHeadline(event.Event{Type: event.ChecksReported, Data: data})
	if !strings.Contains(got, "failing") {
		t.Fatal(got)
	}
}

func TestFilterEvents(t *testing.T) {
	evs := []event.Event{
		{Type: event.ToolCompleted, Data: []byte(`{"tool":"read","output":"ok"}`)},
		{Type: event.RunFailed, Data: []byte(`{"error":"Signal: Killed"}`)},
	}
	if got := filterEvents(evs, ""); len(got) != 2 {
		t.Fatalf("empty query = %v", got)
	}
	if got := filterEvents(evs, "killed"); len(got) != 1 || got[0].Type != event.RunFailed {
		t.Fatalf("data match = %v", got)
	}
	if got := filterEvents(evs, "tool"); len(got) != 1 || got[0].Type != event.ToolCompleted {
		t.Fatalf("type match = %v", got)
	}
	if got := filterEvents(evs, "toolcompleted"); len(got) != 1 || got[0].Type != event.ToolCompleted {
		t.Fatalf("dotless type match = %v", got)
	}
	if got := filterEvents(evs, "absent"); len(got) != 0 {
		t.Fatalf("no match = %v", got)
	}
	if rendered := renderEvents(evs, 80, "absent"); !strings.Contains(stripANSI(rendered), "no events match") {
		t.Fatalf("rendered = %q", stripANSI(rendered))
	}
}

func TestLogSearchKeys(t *testing.T) {
	m := New(Options{})
	m.phase = phaseRunning
	m.input.Blur()
	send := func(msg tea.KeyMsg) Model {
		next, _ := m.handleKey(msg)
		mm, ok := next.(Model)
		if !ok {
			t.Fatalf("handleKey returned %T", next)
		}
		m = mm
		return m
	}
	send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if !m.searchOn {
		t.Fatal("/ did not start search")
	}
	send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("err")})
	if m.searchQuery != "err" {
		t.Fatalf("query = %q", m.searchQuery)
	}
	send(tea.KeyMsg{Type: tea.KeyBackspace})
	if m.searchQuery != "er" {
		t.Fatalf("after backspace = %q", m.searchQuery)
	}
	send(tea.KeyMsg{Type: tea.KeyEsc})
	if m.searchOn || m.searchQuery != "er" {
		t.Fatalf("esc exits search keeping filter: on=%v q=%q", m.searchOn, m.searchQuery)
	}
	send(tea.KeyMsg{Type: tea.KeyEsc})
	if m.searchQuery != "" {
		t.Fatalf("second esc clears filter: q=%q", m.searchQuery)
	}
}
