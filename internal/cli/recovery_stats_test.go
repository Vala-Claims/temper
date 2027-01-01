package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/reflex"
)

func TestPrintRecoveryStatsGroupsByReasonAction(t *testing.T) {
	evs := []event.Event{
		{Type: event.RecoveryOutcome, Data: mustJSON(t, reflex.RecoveryOutcome{Reason: "repeated-error", Action: "critic", Result: "success"})},
		{Type: event.RecoveryOutcome, Data: mustJSON(t, reflex.RecoveryOutcome{Reason: "repeated-error", Action: "critic", Result: "failure"})},
		{Type: event.RecoveryOutcome, Data: mustJSON(t, reflex.RecoveryOutcome{Reason: "repeated-error", Action: "replan", Result: "early"})},
		{Type: event.RecoveryStarted, Data: mustJSON(t, map[string]any{"action": "critic"})},
	}
	var buf bytes.Buffer
	printRecoveryStats(&buf, evs)
	got := buf.String()
	if !strings.Contains(got, "repeated-error critic: 50% success (1/2)") {
		t.Fatalf("missing critic line in:\n%s", got)
	}
	if strings.Contains(got, "replan") {
		t.Fatalf("early-only replan must not print a cell:\n%s", got)
	}
}

func TestPrintRecoveryStatsEmpty(t *testing.T) {
	var buf bytes.Buffer
	printRecoveryStats(&buf, nil)
	if buf.Len() != 0 {
		t.Fatalf("want empty, got %q", buf.String())
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
