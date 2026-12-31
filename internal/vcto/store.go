package vcto

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Ledger persists validated VCTO observations independently of Temper run state.
type Ledger struct {
	db          *sql.DB
	reportStore string
}

// OpenLedger opens or initializes a private SQLite ledger.
func OpenLedger(ctx context.Context, path string) (*Ledger, error) {
	if path == "" {
		return nil, fmt.Errorf("ledger path is empty")
	}
	configuredPath := path
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if err = f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("ledger must be a private regular file (0600): %s", path)
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrateLedger(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize VCTO ledger: %w", err)
	}
	reportStore, err := reviewReportStorePath(configuredPath)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Ledger{db: db, reportStore: reportStore}, nil
}

func migrateLedger(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		var tables int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&tables); err != nil {
			return err
		}
		if tables != 0 {
			return fmt.Errorf("not an empty VCTO database")
		}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE observations (scope TEXT PRIMARY KEY, scan_ns INTEGER NOT NULL, data BLOB NOT NULL);
CREATE TABLE action_journal (scope TEXT NOT NULL, action_key TEXT NOT NULL, owner TEXT NOT NULL, lease_until_ns INTEGER NOT NULL, outcome TEXT NOT NULL DEFAULT '', created_ns INTEGER NOT NULL DEFAULT 0, outcome_ns INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (scope,action_key));
CREATE TABLE snapshot_history (bucket_ns INTEGER NOT NULL, scope TEXT NOT NULL, generated_ns INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY (scope, bucket_ns));
CREATE TABLE pauses (pause_scope TEXT NOT NULL, target TEXT NOT NULL, until_ns INTEGER NOT NULL, reason TEXT NOT NULL, created_by TEXT NOT NULL DEFAULT '', created_ns INTEGER NOT NULL, PRIMARY KEY (pause_scope, target));
CREATE TABLE alert_state (scope TEXT NOT NULL, kind TEXT NOT NULL, subject TEXT NOT NULL, first_seen_ns INTEGER NOT NULL DEFAULT 0, last_notified_ns INTEGER NOT NULL DEFAULT 0, active INTEGER NOT NULL DEFAULT 1, notified INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (scope, kind, subject));
CREATE TABLE policy_versions (file TEXT NOT NULL, version TEXT NOT NULL, content BLOB NOT NULL, first_seen_ns INTEGER NOT NULL, last_seen_ns INTEGER NOT NULL, PRIMARY KEY (file, version));
PRAGMA user_version=7;`); err != nil {
			return err
		}
	case 1, 2, 3, 4, 5, 6, 7:
		var tables int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('observations','action_journal')`).Scan(&tables); err != nil {
			return err
		}
		if tables != 2 {
			return fmt.Errorf("not a VCTO ledger")
		}
		if version >= 5 {
			var tables int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('observations','action_journal','alert_state')`).Scan(&tables); err != nil {
				return err
			}
			if tables != 3 {
				return fmt.Errorf("not a VCTO ledger")
			}
		}
		if version < 6 {
			// A recorded outcome needs its own timestamp: a claim can
			// fail long after it was created, and only the finish time
			// says whether a failure is news or history.
			if _, err := tx.ExecContext(ctx, `ALTER TABLE action_journal ADD COLUMN outcome_ns INTEGER NOT NULL DEFAULT 0;`); err != nil {
				return err
			}
		}
		if version == 1 {
			// Upgrade in place: existing reservations and journal survive.
			if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS snapshot_history (bucket_ns INTEGER NOT NULL, scope TEXT NOT NULL, generated_ns INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY (scope, bucket_ns));`); err != nil {
				return err
			}
		}
		if version < 3 {
			// Pauses arrive with the version that introduces them.
			if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS pauses (pause_scope TEXT NOT NULL, target TEXT NOT NULL, until_ns INTEGER NOT NULL, reason TEXT NOT NULL, created_by TEXT NOT NULL DEFAULT '', created_ns INTEGER NOT NULL, PRIMARY KEY (pause_scope, target));`); err != nil {
				return err
			}
		}
		if version < 4 {
			// claim creation timestamps make held-since honest; claims
			// written before this migration read as zero (unknown).
			if _, err := tx.ExecContext(ctx, `ALTER TABLE action_journal ADD COLUMN created_ns INTEGER NOT NULL DEFAULT 0;`); err != nil {
				return err
			}
		}
		if version < 7 {
			// Policy snapshots let operators roll a policy file back to
			// the exact bytes an earlier pass loaded (as a content hash).
			if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS policy_versions (file TEXT NOT NULL, version TEXT NOT NULL, content BLOB NOT NULL, first_seen_ns INTEGER NOT NULL, last_seen_ns INTEGER NOT NULL, PRIMARY KEY (file, version));`); err != nil {
				return err
			}
		}
		if version < 5 {
			// alert incidents are durable so a repeated scan does not
			// re-notify and a verified recovery allows a later recurrence.
			if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS alert_state (scope TEXT NOT NULL, kind TEXT NOT NULL, subject TEXT NOT NULL, first_seen_ns INTEGER NOT NULL DEFAULT 0, last_notified_ns INTEGER NOT NULL DEFAULT 0, active INTEGER NOT NULL DEFAULT 1, notified INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (scope, kind, subject));`); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version=7;`); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported VCTO ledger version %d", version)
	}
	return tx.Commit()
}

// Close releases the ledger's database connection.
func (l *Ledger) Close() error { return l.db.Close() }

// DefaultLedgerPath is the shared SQLite ledger location used by every VCTO
// command when --db is not set.
const DefaultLedgerPath = ".temper/vcto.db"

// ErrScanSuperseded reports that a save lost to an equal or newer stored
// scan. It is a benign outcome: the ledger already covers this observation.
var ErrScanSuperseded = errors.New("a newer or identical scan is already stored")

func (l *Ledger) save(ctx context.Context, scope Enrollment, at time.Time, o observation) error {
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	result, err := l.db.ExecContext(ctx, `INSERT INTO observations(scope, scan_ns, data) VALUES (?, ?, ?)
ON CONFLICT(scope) DO UPDATE SET scan_ns=excluded.scan_ns, data=excluded.data WHERE excluded.scan_ns > observations.scan_ns`, scope.key(), at.UnixNano(), data)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrScanSuperseded
	}
	return nil
}

// Cached renders the last complete observation. It never contacts an upstream.
func (l *Ledger) Cached(ctx context.Context, scope Enrollment, now time.Time) (ReconcileView, error) {
	var data []byte
	err := l.db.QueryRowContext(ctx, `SELECT data FROM observations WHERE scope=?`, scope.key()).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return ReconcileView{}, fmt.Errorf("no complete observation for this enrollment")
	}
	if err != nil {
		return ReconcileView{}, err
	}
	var o observation
	if err := json.Unmarshal(data, &o); err != nil {
		return ReconcileView{}, err
	}
	// Cached renders the last complete observation. The fact computed
	// alongside is discarded: cached reads never append history.
	view, _, err := o.view(now, true)
	if err != nil {
		return ReconcileView{}, err
	}
	return view, nil
}

// ClaimAction reserves a local action key once. An expired incomplete claim
// is deliberately not reissued: a future executor must reconcile its outcome.
func (l *Ledger) ClaimAction(ctx context.Context, scope Enrollment, key, owner string, until time.Time) (bool, error) {
	if len(scope.repos) == 0 || len(scope.teams) == 0 || key == "" || owner == "" || until.IsZero() {
		return false, fmt.Errorf("invalid action claim")
	}
	r, err := l.db.ExecContext(ctx, `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns) VALUES (?,?,?,?) ON CONFLICT(scope,action_key) DO NOTHING`, scope.key(), key, owner, until.UnixNano())
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// FinishAction records a verified outcome for a claim owned by owner.
func (l *Ledger) FinishAction(ctx context.Context, scope Enrollment, key, owner, outcome string) (bool, error) {
	if outcome == "" {
		return false, fmt.Errorf("action outcome is required")
	}
	r, err := l.db.ExecContext(ctx, `UPDATE action_journal SET outcome=?, outcome_ns=? WHERE scope=? AND action_key=? AND owner=? AND outcome=''`, outcome, time.Now().UnixNano(), scope.key(), key, owner)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// ReleaseAction deletes an unfinished claim owned by owner so a later
// attempt at the same revision can claim again. Safe only when the
// caller verified nothing was written (triage preflight failures);
// once a write may have landed the claim must be retained instead.
func (l *Ledger) ReleaseAction(ctx context.Context, scope Enrollment, key, owner string) (bool, error) {
	r, err := l.db.ExecContext(ctx, `DELETE FROM action_journal WHERE scope=? AND action_key=? AND owner=? AND outcome=''`, scope.key(), key, owner)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}
