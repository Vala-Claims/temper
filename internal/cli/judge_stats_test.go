package cli

import (
	"bytes"
	"testing"

	"github.com/Vala-Claims/temper/internal/event"
)

func TestPrintJudgeStatsGroupsByKind(t *testing.T) {
	evs := []event.Event{
		{Type: event.JudgeFailed, Data: mustJSON(t, map[string]any{"kind": "timeout"})},
		{Type: event.JudgeFailed, Data: mustJSON(t, map[string]any{"kind": "provider"})},
		{Type: event.JudgeFailed, Data: mustJSON(t, map[string]any{"kind": "unusable"})},
		{Type: event.JudgeFailed, Data: mustJSON(t, map[string]any{"kind": "unusable"})},
		{Type: event.RunCompleted, Data: mustJSON(t, map[string]any{})},
	}
	var buf bytes.Buffer
	printJudgeStats(&buf, evs)
	want := "judge failures:\n  timeout: 1\n  provider: 1\n  unusable: 2\n"
	if buf.String() != want {
		t.Fatalf("got %q want %q", buf.String(), want)
	}
}
