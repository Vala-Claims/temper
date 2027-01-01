package run

import (
	"context"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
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
