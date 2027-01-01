package run

import (
	"context"
	"encoding/json"

	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/reflex"
)

// pendingOutcome is one applied recovery awaiting its verdict: the first
// Progressing/Complete assessment within OutcomeWindow assessments, or
// "early" when the run ends before the window closes.
type pendingOutcome struct {
	action string
	reason string
	agent  string
	model  string
	seen   int // assessments observed since application
}

func (m *Manager) recoveryStats(ctx context.Context) *reflex.RecoveryStats {
	// Stats are recomputed from journaled recovery.outcome events across
	// recent runs on each pick: no in-memory cache to drift from the
	// event store. One run almost never holds MinOutcomeSamples.
	runs, err := m.Store.ListRecent(ctx, 20)
	if err != nil {
		return nil
	}
	stats := &reflex.RecoveryStats{}
	for _, r := range runs {
		evs, err := m.Store.ListEvents(ctx, r.ID)
		if err != nil {
			continue
		}
		for _, ev := range evs {
			if ev.Type != event.RecoveryOutcome {
				continue
			}
			var o reflex.RecoveryOutcome
			if json.Unmarshal(ev.Data, &o) == nil && o.Result != "" && o.Reason != "" && o.Action != "" {
				stats.Add(o)
			}
		}
	}
	if len(stats.ByReasonAction) == 0 {
		return nil
	}
	return stats
}

// scorePendingOutcome emits a recovery.outcome for the pending recovery
// when state is Progressing/Complete (success), or when the run is ending
// (early). It is a no-op outside those states and when nothing is pending.
func (m *Manager) scorePendingOutcome(ctx context.Context, state reflex.ProgressState, ending bool) {
	if m.sess == nil {
		return
	}
	p := m.sess.pendingOutcome
	if p == nil {
		return
	}
	p.seen++
	switch {
	case state == reflex.Progressing || state == reflex.Complete:
		m.emitOutcome(ctx, p, "success")
	case ending:
		m.emitOutcome(ctx, p, "early")
	case p.seen >= reflex.OutcomeWindow:
		m.emitOutcome(ctx, p, "failure")
	}
}

func (m *Manager) emitOutcome(ctx context.Context, p *pendingOutcome, result string) {
	m.emit(ctx, event.RecoveryOutcome, "reflex", map[string]any{
		"reason": p.reason, "action": p.action, "agent": p.agent, "model": p.model,
		"result": result, "steps": p.seen,
	})
	m.sess.pendingOutcome = nil
}

func (m *Manager) beginOutcome(action, reason string) {
	if m.sess == nil {
		return
	}
	m.sess.pendingOutcome = &pendingOutcome{action: action, reason: reason, agent: m.rec.Agent, model: m.rec.Model}
}
