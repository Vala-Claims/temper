package vcto

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// The serial lock is a lock, not a receipt: a verified release must make the
// slot immediately re-acquirable for the same pull request.
func TestPRSerialLifecycle(t *testing.T) {
	db := filepath.Join(t.TempDir(), "ledger.db")
	l, err := OpenLedger(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	now := time.Now()
	acquired, reason, err := l.ReservePRSerial(context.Background(), "demo/api", 3, 1, "omp", "pr-x", now, now.Add(time.Hour))
	if err != nil || !acquired {
		t.Fatalf("first acquire: %v %q %v", acquired, reason, err)
	}
	// A second reservation for the same PR serializes; a different PR counts
	// against the repository limit.
	if acquired, _, err := l.ReservePRSerial(context.Background(), "demo/api", 3, 2, "omp", "pr-x2", now, now.Add(time.Hour)); err != nil || acquired {
		t.Fatalf("same PR not serialized: %v %v", acquired, err)
	}
	if acquired, reason, err := l.ReservePRSerial(context.Background(), "demo/api", 4, 1, "omp", "pr-y", now, now.Add(time.Hour)); err != nil || acquired {
		t.Fatalf("limit not enforced: %v %q %v", acquired, reason, err)
	}
	if ok, err := l.ReleasePRSerial(context.Background(), "demo/api", 3, "omp", "no_launch:pr-x"); err != nil || !ok {
		t.Fatalf("release: %v %v", ok, err)
	}
	acquired, reason, err = l.ReservePRSerial(context.Background(), "demo/api", 3, 1, "omp", "pr-z", now, now.Add(time.Hour))
	if err != nil || !acquired {
		t.Fatalf("re-acquire after release: %v %q %v", acquired, reason, err)
	}
	// Only the exact owner releases; a stranger must not free someone's slot.
	if ok, err := l.ReleasePRSerial(context.Background(), "demo/api", 3, "other", "completed:r"); err != nil || ok {
		t.Fatalf("foreign release accepted: %v %v", ok, err)
	}
}

// A run that dies without a verified outcome holds its slot only until the
// lease expires; recovery must free both the per-PR lock and worker claims.
func TestExpiredReservationsAreReclaimed(t *testing.T) {
	db := filepath.Join(t.TempDir(), "ledger.db")
	l, err := OpenLedger(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	later, sooner := time.Now(), time.Now().Add(-time.Minute)
	// A stale per-PR lock (empty outcome, expired lease) counts against the
	// repository limit only for the count's own deadline, never a stale one.
	l.db.ExecContext(context.Background(), `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,created_ns) VALUES (?,?,?,?,?)`, prSerialScope, prSerialKey("demo/api", 9), "omp", sooner.UnixNano(), sooner.UnixNano())
	if acquired, reason, err := l.ReservePRSerial(context.Background(), "demo/api", 3, 1, "omp", "pr-old", later, later.Add(time.Hour)); err != nil || !acquired {
		t.Fatalf("stale lock must not block a live lease: %v %q %v", acquired, reason, err)
	}
	// The recovery sweep deletes every expired held row in both scopes.
	l.db.ExecContext(context.Background(), `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,created_ns) VALUES (?,?,?,?,?)`, dispatchJournalScope, "demo/api\x00review\x00pr-9", "omp", sooner.UnixNano(), sooner.UnixNano())
	n, err := l.ReleaseExpiredReservations(context.Background(), later)
	if err != nil || n != 2 {
		t.Fatalf("reclaimed %d rows: %v", n, err)
	}
	// A live lease or a finished row is never deleted by the sweep.
	if acquired, reason, err := l.ReservePRSerial(context.Background(), "demo/api", 4, 2, "omp", "pr-live", later, later.Add(time.Hour)); err != nil || !acquired || reason != "" {
		t.Fatalf("live reservation: %v %q %v", acquired, reason, err)
	}
	n, err = l.ReleaseExpiredReservations(context.Background(), later)
	if err != nil || n != 0 {
		t.Fatalf("sweep must spare live leases and finished rows: %d %v", n, err)
	}
	if _, err := l.db.ExecContext(context.Background(), `DELETE FROM action_journal WHERE scope=?`, prSerialScope); err != nil {
		t.Fatal(err)
	}
	// A finished row is audit history: the sweep spares it even though its
	// lease is also in the past.
	if _, err := l.db.ExecContext(context.Background(), `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns) VALUES (?,?,?,?,?,?)`,
		prSerialScope, prSerialKey("demo/api", 5), "omp", sooner.UnixNano(), "completed:run", sooner.UnixNano()); err != nil {
		t.Fatal(err)
	}
	if n, err := l.ReleaseExpiredReservations(context.Background(), later); err != nil || n != 0 {
		t.Fatalf("finished row must stay: %d %v", n, err)
	}
}
