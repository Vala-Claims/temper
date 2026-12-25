package vcto

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// prSerialScope holds one row per pull request with an active launch. Held
// rows (empty outcome) serialize conflicting work per PR and, counted per
// repository, enforce the configured concurrency limit atomically — this scope
// is deliberately separate from the dispatch journal the dashboard reads.
const prSerialScope = "vcto-pr-serial"

func maxPRConcurrency(o PRDispatchOptions) int {
	if o.Policy.MaxConcurrent > 0 {
		return o.Policy.MaxConcurrent
	}
	return 1
}

func prSerialKey(repo string, pr int) string {
	return strings.ToLower(repo) + "#" + strconv.Itoa(pr)
}

// ReleaseExpiredReservations deletes held reservation rows whose lease has
// expired: per-PR serial locks and dispatch worker claims. The lease is the
// deadline for a verified outcome; without recovery, one run that dies
// without recording one holds its slot — and through the concurrency limit
// the whole queue — forever. The next dispatch pass reclaims the capacity
// automatically. Live leases are never touched, so nothing is relaunched
// while its run may still be working.
func (l *Ledger) ReleaseExpiredReservations(ctx context.Context, now time.Time) (int64, error) {
	r, err := l.db.ExecContext(ctx, `DELETE FROM action_journal WHERE scope IN (?,?) AND outcome='' AND lease_until_ns > 0 AND lease_until_ns < ?`,
		prSerialScope, dispatchJournalScope, now.UnixNano())
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	return n, err
}

// ReservePRSerial atomically claims the launch slot for one pull request.
// The count-then-insert pair runs inside the ledger's immediate transaction,
// so competing schedulers can never exceed the repository limit together,
// and a held row for the same PR serializes its conflicting jobs. Unresolved
// rows keep consuming capacity until a verified outcome releases them.
func (l *Ledger) ReservePRSerial(ctx context.Context, repo string, pr, limit int, worker, job string, now, until time.Time) (bool, string, error) {
	if pr < 1 || limit < 1 || !teamPattern.MatchString(worker) || strings.TrimSpace(job) == "" || !until.After(now) {
		return false, "", fmt.Errorf("serial reservation requires a pull request, limit, worker and job")
	}
	prefix := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(repo)) + "#"
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return false, "", err
	}
	defer tx.Rollback()
	var held int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_journal WHERE scope=? AND outcome='' AND lease_until_ns > ? AND action_key LIKE ? ESCAPE '\'`, prSerialScope, now.UnixNano(), prefix+"%").Scan(&held); err != nil {
		return false, "", err
	}
	if held >= limit {
		return false, "repository concurrency limit reached", nil
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,created_ns) VALUES (?,?,?,?,?) ON CONFLICT(scope,action_key) DO NOTHING`,
		prSerialScope, prSerialKey(repo, pr), worker, until.UnixNano(), now.UnixNano())
	if err != nil {
		return false, "", err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return false, "another job is already running for this pull request", err
	}
	if err := tx.Commit(); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// ReleasePRSerial frees the per-PR slot after an externally verified run
// outcome by deleting the lock row (the dispatch claim remains the audit
// trail). An uncertain outcome keeps the row held only until its lease
// expires; ReleaseExpiredReservations then reclaims the capacity, so a run
// that dies without recording a terminal state cannot wedge the queue.
func (l *Ledger) ReleasePRSerial(ctx context.Context, repo string, pr int, worker, outcome string) (bool, error) {
	if strings.TrimSpace(outcome) == "" || !teamPattern.MatchString(worker) {
		return false, fmt.Errorf("serial release requires a worker and verified outcome")
	}
	r, err := l.db.ExecContext(ctx, `DELETE FROM action_journal WHERE scope=? AND action_key=? AND owner=? AND outcome=''`,
		prSerialScope, prSerialKey(repo, pr), worker)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}
