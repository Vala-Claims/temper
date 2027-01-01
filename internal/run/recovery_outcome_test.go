package run

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/reflex"
)

func TestScorePendingOutcomeSuccessWithinWindow(t *testing.T) {
	m, err := Open(config.Defaults(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.sess = &session{}
	m.beginOutcome("critic", "repeated-error")
	m.scorePendingOutcome(context.Background(), reflex.Progressing, false)
	if m.sess.pendingOutcome != nil {
		t.Fatal("success must clear pending outcome")
	}
}

func TestScorePendingOutcomeFailureAfterWindow(t *testing.T) {
	m, err := Open(config.Defaults(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.sess = &session{}
	m.beginOutcome("critic", "repeated-error")
	for i := 0; i < 2; i++ {
		m.scorePendingOutcome(context.Background(), reflex.Stalled, false)
		if m.sess.pendingOutcome == nil {
			t.Fatalf("cleared early at %d", i)
		}
	}
	m.scorePendingOutcome(context.Background(), reflex.Stalled, false)
	if m.sess.pendingOutcome != nil {
		t.Fatal("window expiry must score failure")
	}
}

func TestScorePendingOutcomeEarlyWhenRunEnds(t *testing.T) {
	m, err := Open(config.Defaults(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.sess = &session{}
	m.beginOutcome("critic", "repeated-error")
	m.scorePendingOutcome(context.Background(), reflex.Uncertain, true)
	if m.sess.pendingOutcome != nil {
		t.Fatal("ending must clear pending outcome")
	}
	evs, err := m.Store.ListEvents(context.Background(), m.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range evs {
		if ev.Type != event.RecoveryOutcome {
			continue
		}
		var d struct {
			Result string `json:"result"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.Result == "early" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no stored early outcome in %v", evs)
	}
}

func TestScorePendingOutcomeStoresResult(t *testing.T) {
	m, err := Open(config.Defaults(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.sess = &session{}
	m.beginOutcome("critic", "repeated-error")
	m.scorePendingOutcome(context.Background(), reflex.Progressing, false)
	evs, err := m.Store.ListEvents(context.Background(), m.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, ev := range evs {
		if ev.Type != event.RecoveryOutcome {
			continue
		}
		var d struct {
			Result string `json:"result"`
			Action string `json:"action"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.Result == "success" && d.Action == "critic" && d.Reason == "repeated-error" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no stored success outcome in %v", evs)
	}
}
