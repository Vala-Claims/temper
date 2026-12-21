package vcto

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// Pause scopes. A pause is a durable, gate-honored stop signal stored in the
// shared ledger: it affects new dispatches only — running work is never
// killed, and releasing a held claim stays dispatch resolve's job.
const (
	PauseScopeWorker     = "worker"
	PauseScopeRepository = "repository"
	PauseScopeFactory    = "factory"
)

// FactoryPauseTarget is the target stored for scope=factory, which takes no
// --target.
const FactoryPauseTarget = "factory"

// Pause is one active stop signal as the gates read it.
type Pause struct {
	Scope     string    `json:"scope"`
	Target    string    `json:"target"`
	Until     time.Time `json:"until"`
	Reason    string    `json:"reason"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Active reports whether the pause still binds at now. Expiry is evaluated
// at read time; a lifted or expired pause is gone, not dormant.
func (p Pause) Active(now time.Time) bool { return p.Until.After(now) }

// Describe renders the gate-refusal fragment naming the pause verbatim, so
// every refusal and every preview shows the same words.
func (p Pause) Describe() string {
	target := p.Target
	if p.Scope == PauseScopeFactory {
		target = "the factory"
	} else if target == "" {
		target = "every worker"
	}
	return fmt.Sprintf("%s is paused until %s (reason: %s)", target, p.Until.UTC().Format(time.RFC3339), p.Reason)
}

// pauseBlockReason returns the refusal fragment when one of the pauses binds,
// matching factory pauses first (they are the widest), then the exact target.
func pauseBlockReason(pauses []Pause, pauseScope, target string, now time.Time) (string, bool) {
	for _, p := range pauses {
		if !p.Active(now) {
			continue
		}
		switch {
		case p.Scope == PauseScopeFactory:
			return p.Describe(), true
		case p.Scope == pauseScope && strings.EqualFold(p.Target, target):
			return p.Describe(), true
		}
	}
	return "", false
}

// PauseBlocksDispatch is the dispatch-gate consult: factory pauses block
// every build; repository pauses block that repo; worker pauses block the
// named worker.
func PauseBlocksDispatch(pauses []Pause, repo, worker string, now time.Time) (string, bool) {
	if r, ok := pauseBlockReason(pauses, PauseScopeRepository, repo, now); ok {
		return r, true
	}
	return pauseBlockReason(pauses, PauseScopeWorker, worker, now)
}

// ValidatePause checks one pause write before it reaches the ledger.
func ValidatePause(p *Pause) error {
	switch p.Scope {
	case PauseScopeFactory:
		p.Target = FactoryPauseTarget
	case PauseScopeWorker:
		if !teamPattern.MatchString(strings.TrimSpace(p.Target)) {
			return fmt.Errorf("worker pauses require a valid worker ID via --target")
		}
	case PauseScopeRepository:
		if !repoPattern.MatchString(strings.TrimSpace(p.Target)) {
			return fmt.Errorf("repository pauses require a valid OWNER/REPO via --target")
		}
		p.Target = strings.ToLower(strings.TrimSpace(p.Target))
	default:
		return fmt.Errorf("unknown pause scope %q: worker, repository, or factory", p.Scope)
	}
	p.Reason = strings.TrimSpace(p.Reason)
	if p.Reason == "" {
		return fmt.Errorf("pauses require --reason so every refusal explains itself")
	}
	if p.Until.IsZero() || !p.Until.After(time.Now()) {
		return fmt.Errorf("pauses require --until in the future (RFC3339)")
	}
	if p.CreatedBy == "" {
		p.CreatedBy = "operator"
	}
	return nil
}

// ActivePauses returns every unexpired pause, lazily clearing expired rows
// on the way (idempotent housekeeping; an expired pause is gone, not stale).
func (l *Ledger) ActivePauses(ctx context.Context, now time.Time) ([]Pause, error) {
	if _, err := l.db.ExecContext(ctx, `DELETE FROM pauses WHERE until_ns <= ?`, now.UnixNano()); err != nil {
		return nil, err
	}
	return l.readPauses(ctx, now)
}

func (l *Ledger) readPauses(ctx context.Context, now time.Time) ([]Pause, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT pause_scope, target, until_ns, reason, created_by, created_ns FROM pauses WHERE until_ns > ? ORDER BY created_ns ASC`, now.UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pause{}
	for rows.Next() {
		var p Pause
		var untilNS, createdNS int64
		if err := rows.Scan(&p.Scope, &p.Target, &untilNS, &p.Reason, &p.CreatedBy, &createdNS); err != nil {
			return nil, err
		}
		p.Until = time.Unix(0, untilNS).UTC()
		p.CreatedAt = time.Unix(0, createdNS).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPause writes one pause (upsert per scope+target — the latest pause
// wins) and verifies it by reading back. Preview calls never reach here.
func (l *Ledger) SetPause(ctx context.Context, p *Pause, now time.Time) (Pause, error) {
	if err := ValidatePause(p); err != nil {
		return Pause{}, err
	}
	p.CreatedAt = now.UTC()
	if p.CreatedBy == "" {
		if user := os.Getenv("USER"); user != "" {
			p.CreatedBy = user
		}
	}
	result, err := l.db.ExecContext(ctx, `INSERT INTO pauses(pause_scope, target, until_ns, reason, created_by, created_ns) VALUES (?,?,?,?,?,?)
ON CONFLICT(pause_scope, target) DO UPDATE SET until_ns=excluded.until_ns, reason=excluded.reason, created_by=excluded.created_by, created_ns=excluded.created_ns`,
		p.Scope, p.Target, p.Until.UnixNano(), p.Reason, p.CreatedBy, p.CreatedAt.UnixNano())
	if err != nil {
		return Pause{}, err
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return Pause{}, fmt.Errorf("pause write affected no rows")
	}
	// Read-back verification: the exit path never trusts the write alone.
	pauses, err := l.ActivePauses(ctx, now)
	if err != nil {
		return Pause{}, fmt.Errorf("pause read-back failed: %w", err)
	}
	for _, stored := range pauses {
		if stored.Scope == p.Scope && strings.EqualFold(stored.Target, p.Target) && stored.Until.Equal(p.Until.UTC()) {
			return stored, nil
		}
	}
	return Pause{}, fmt.Errorf("pause write did not read back (scope=%s target=%s)", p.Scope, p.Target)
}

// LiftPause removes one pause and verifies the removal by re-reading.
// Returns whether a row was actually removed.
func (l *Ledger) LiftPause(ctx context.Context, scope, target string, now time.Time) (bool, error) {
	if target == "" && scope == PauseScopeFactory {
		target = FactoryPauseTarget
	}
	result, err := l.db.ExecContext(ctx, `DELETE FROM pauses WHERE pause_scope=? AND target=?`, scope, target)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if _, err := l.ActivePauses(ctx, now); err != nil {
		return false, fmt.Errorf("lift read-back failed: %w", err)
	}
	return n > 0, nil
}
