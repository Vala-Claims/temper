package vcto

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

// DispatchReservation identifies a durable worker claim. A caller must check
// that Acquired is true before launching; a replay is never a launch signal.
type DispatchReservation struct {
	Decision DispatchDecision
	Acquired bool
}

const dispatchJournalScope = "vcto-dispatch"

// ReserveWorker atomically selects and claims a worker for a stable job ID.
// Unresolved claims, including expired ones, still consume capacity until an
// operator or executor verifies the outcome. Retrying a job never relaunches it.
func (l *Ledger) ReserveWorker(ctx context.Context, cfg config.Config, req DispatchRequest, pool []WorkerStatus, jobID string, now, until time.Time) (DispatchReservation, error) {
	if strings.TrimSpace(jobID) == "" || jobID != strings.TrimSpace(jobID) || !until.After(now) {
		return DispatchReservation{}, fmt.Errorf("dispatch requires a stable job ID and a future lease deadline")
	}
	key := dispatchJobKey(req, jobID)
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return DispatchReservation{}, err
	}
	defer tx.Rollback()
	var owner string
	err = tx.QueryRowContext(ctx, `SELECT owner FROM action_journal WHERE scope=? AND action_key=?`, dispatchJournalScope, key).Scan(&owner)
	if err == nil {
		return DispatchReservation{Decision: DispatchDecision{State: "already_reserved", Checks: []DispatchCheck{{Worker: owner, Reason: "job already has a durable claim; do not relaunch"}}}}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return DispatchReservation{}, err
	}

	workers := append([]WorkerStatus(nil), pool...)
	for i := range workers {
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE scope=? AND owner=? AND outcome=''`, dispatchJournalScope, workers[i].ID).Scan(&active); err != nil {
			return DispatchReservation{}, err
		}
		// Active may include external runs not represented in this ledger.
		// Addition is conservative if a caller reports overlapping counts.
		if workers[i].Active >= 0 && workers[i].Active < workers[i].Capacity && workers[i].Capacity <= 1_000_000 {
			workers[i].Active += min(active, 1_000_000)
		}
	}
	decision, err := SelectWorker(cfg, req, workers, now)
	if err != nil {
		return DispatchReservation{}, err
	}
	if decision.Selected == nil {
		return DispatchReservation{Decision: decision}, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,created_ns) VALUES (?,?,?,?,?)`, dispatchJournalScope, key, decision.Selected.Worker, until.UnixNano(), now.UnixNano()); err != nil {
		return DispatchReservation{}, err
	}
	if err := tx.Commit(); err != nil {
		return DispatchReservation{}, err
	}
	return DispatchReservation{Decision: decision, Acquired: true}, nil
}

// FinishDispatch releases capacity after an externally verified run outcome.
// The original job remains reserved for deduplication; use a new stable job ID
// for an explicitly authorized retry after reconciliation.
func (l *Ledger) FinishDispatch(ctx context.Context, req DispatchRequest, jobID, worker, outcome string) (bool, error) {
	if strings.TrimSpace(jobID) == "" || strings.TrimSpace(outcome) == "" || !teamPattern.MatchString(worker) {
		return false, fmt.Errorf("dispatch completion requires a job, worker and verified outcome")
	}
	r, err := l.db.ExecContext(ctx, `UPDATE action_journal SET outcome=?, outcome_ns=? WHERE scope=? AND action_key=? AND owner=? AND outcome=''`, outcome, time.Now().UnixNano(), dispatchJournalScope, dispatchJobKey(req, jobID), worker)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

func dispatchJobKey(req DispatchRequest, jobID string) string {
	return strings.ToLower(req.Repo) + "\x00" + req.Role + "\x00" + jobID
}
