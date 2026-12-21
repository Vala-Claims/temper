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
