package run

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/store"
)

func TestHydratePricesLedgerByModelWithSwitch(t *testing.T) {
	cfg := config.Defaults()
	mgr, err := Open(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	evs := []event.Event{
		{Type: event.ModelCalled, Data: mustJSON(t, map[string]any{"model": "gpt-5", "provider": "openai"})},
		{Type: event.ModelCompleted, Data: mustJSON(t, map[string]any{"tokens": map[string]any{"PromptTokens": 1000, "CompletionTokens": 1000}})},
		{Type: event.ModelCalled, Data: mustJSON(t, map[string]any{"model": "claude-sonnet-4-5", "provider": "anthropic"})},
		{Type: event.ModelCompleted, Data: mustJSON(t, map[string]any{"tokens": map[string]any{"PromptTokens": 1000, "CompletionTokens": 1000}})},
	}
	mgr.Hydrate(store.Run{ID: "r1", Goal: "x", State: "running"}, evs)
	snap := mgr.Hub.Get()
	if math.Abs(snap.BudgetUsed-0.02925) > 1e-9 {
		t.Fatalf("switch cost: %v want 0.02925", snap.BudgetUsed)
	}
	if snap.CostEstimate {
		t.Fatal("known models must not be estimates")
	}
}

func TestHydrateLocalFreeUnknownEstimate(t *testing.T) {
	cfg := config.Defaults()
	mgr, err := Open(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	evs := []event.Event{
		{Type: event.ModelCalled, Data: mustJSON(t, map[string]any{"model": "lfm2.5-2.6b", "provider": "ollama"})},
		{Type: event.ModelCompleted, Data: mustJSON(t, map[string]any{"tokens": map[string]any{"PromptTokens": 5000, "CompletionTokens": 5000}})},
		{Type: event.ModelCalled, Data: mustJSON(t, map[string]any{"model": "v9", "provider": "mystery"})},
		{Type: event.ModelCompleted, Data: mustJSON(t, map[string]any{"tokens": map[string]any{"PromptTokens": 1000, "CompletionTokens": 1000}})},
	}
	mgr.Hydrate(store.Run{ID: "r2", Goal: "x", State: "running"}, evs)
	snap := mgr.Hub.Get()
	if math.Abs(snap.BudgetUsed-0.004) > 1e-9 {
		t.Fatalf("local free + unknown estimate: %v want 0.004", snap.BudgetUsed)
	}
	if !snap.CostEstimate {
		t.Fatal("unknown model must mark the cost an estimate")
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

func TestHydrateRestoresTokenTotals(t *testing.T) {
	cfg := config.Defaults()
	mgr, err := Open(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	evs := []event.Event{
		{Type: event.ModelCalled, Data: mustJSON(t, map[string]any{"model": "gpt-5", "provider": "openai"})},
		{Type: event.ModelCompleted, Data: mustJSON(t, map[string]any{"tokens": map[string]any{"PromptTokens": 700, "CompletionTokens": 300}})},
	}
	mgr.Hydrate(store.Run{ID: "r3", Goal: "x", State: "running"}, evs)
	snap := mgr.Hub.Get()
	if snap.TokensPrompt != 700 || snap.TokensCompletion != 300 || snap.TokensWorker != 1000 {
		t.Fatalf("token totals lost: %+v", snap)
	}
}
