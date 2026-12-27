package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/event"
)

// The diff viewer (`d` in a running/done/inspect view) renders the unified
// diff carried by a tool event: a `patch` request's diff argument, or a
// completed tool output that is itself a unified diff (e.g. `git diff`).
// The diff-carrying events are snapshotted when the overlay opens; ↑/↓
// (or j/k) cycle through them, esc closes.

// eventDiff extracts (title, diff text) from an event, if it carries one.
func eventDiff(ev event.Event) (string, string, bool) {
	var d map[string]any
	if len(ev.Data) == 0 || json.Unmarshal(ev.Data, &d) != nil {
		return "", "", false
	}
	tool := asString(d["tool"])
	if tool == "patch" {
		if diff := diffFromArgs(d["args"]); diff != "" {
			return fmt.Sprintf("seq %d · patch", ev.Sequence), diff, true
		}
	}
	if out := asString(d["output"]); out != "" && looksLikeDiff(out) {
		title := fmt.Sprintf("seq %d · %s", ev.Sequence, ev.Type)
		if tool != "" {
			title += " · " + tool
		}
		return title, out, true
	}
	return "", "", false
}

// diffFromArgs pulls the diff text out of a patch tool's args, which arrive
// either as a decoded object or as a JSON string (provider-dependent).
func diffFromArgs(args any) string {
	switch a := args.(type) {
	case map[string]any:
		return asString(a["diff"])
	case string:
		var m map[string]any
		if json.Unmarshal([]byte(a), &m) == nil {
			if diff := asString(m["diff"]); diff != "" {
				return diff
			}
		}
		if looksLikeDiff(a) {
			return a
		}
	}
	return ""
}

// looksLikeDiff reports whether text contains a unified-diff hunk header.
func looksLikeDiff(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, "@@ ") || strings.HasPrefix(line, "diff --git ") {
			return true
		}
	}
	return false
}

// openDiff snapshots the diff-carrying events of the current run and opens
// the overlay on the latest one (or notes that there is none yet).
func (m *Model) openDiff() {
	if m.hub == nil {
		m.hint = "no diff — no run attached"
		m.hintAt = time.Now()
		return
	}
	m.diffList = m.diffList[:0]
	for _, ev := range m.hub.Get().Events {
		if _, _, ok := eventDiff(ev); ok {
			m.diffList = append(m.diffList, ev)
		}
	}
	if len(m.diffList) == 0 {
		m.hint = "no diff in this run yet"
		m.hintAt = time.Now()
		return
	}
	m.diffIdx = len(m.diffList) - 1
	m.overlay = overlayDiff
}

func (m *Model) stepDiff(delta int) {
	if len(m.diffList) == 0 {
		return
	}
	m.diffIdx += delta
	if m.diffIdx < 0 {
		m.diffIdx = 0
	}
	if m.diffIdx >= len(m.diffList) {
		m.diffIdx = len(m.diffList) - 1
	}
}

func (m Model) diffOverlay() string {
	if len(m.diffList) == 0 || m.diffIdx >= len(m.diffList) {
		return overlayBox("diff", dimStyle.Render("no diff in this run yet"), m.width)
	}
	title, diff, _ := eventDiff(m.diffList[m.diffIdx])
	head := fmt.Sprintf("diff %d/%d · %s", m.diffIdx+1, len(m.diffList), title)
	body := renderDiffLines(diff, m.width)
	body += "\n" + dimStyle.Render("↑↓ cycle patches · esc close")
	return overlayBox(head, body, m.width)
}

// renderDiffLines colors unified-diff lines (+ green, − red, @@ yellow)
// and bounds the output so a huge patch cannot flood the pane.
func renderDiffLines(diff string, width int) string {
	const maxLines = 300
	lines := strings.Split(strings.TrimSuffix(diff, "\n"), "\n")
	var b strings.Builder
	for i, line := range lines {
		if i >= maxLines {
			b.WriteString(dimStyle.Render(fmt.Sprintf("… +%d more lines", len(lines)-i)))
			break
		}
		clipped := clipWidth(line, width)
		switch {
		case strings.HasPrefix(line, "@@"):
			b.WriteString(yellow.Render(clipped))
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			b.WriteString(green.Render(clipped))
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			b.WriteString(red.Render(clipped))
		default:
			b.WriteString(dimStyle.Render(clipped))
		}
		b.WriteString("\n")
	}
	return b.String()
}
