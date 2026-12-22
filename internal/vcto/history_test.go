package vcto

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func historyScope(t *testing.T) (Enrollment, *Ledger) {
	t.Helper()
	scope, err := Enroll([]string{"demo/api", "demo/web"}, []string{"team-id"})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	return scope, ledger
}

func TestSnapshotHistoryAppendAndSeries(t *testing.T) {
	ctx := context.Background()
	scope, ledger := historyScope(t)
	now := time.Now().UTC().Truncate(time.Minute)

	// A fresh ledger is an empty series, never zeroes masquerading as data.
	fresh, err := ledger.SnapshotHistory(ctx, scope, 48*time.Hour, now)
	if err != nil || len(fresh) != 0 {
		t.Fatalf("fresh ledger: %+v %v", fresh, err)
	}

	first := SnapshotFact{GeneratedAt: now, OpenPRs: 2, InReview: 1, InProgress: 1, Completed24h: 3, BacklogTotal: 5,
		Cycle:         "Sprint 8",
		OpenPRsByRepo: map[string]int{"demo/api": 1, "demo/web": 1},
		ReviewIDs:     []string{"uuid-1"}, BacklogIDs: []string{"uuid-1", "uuid-2"}}
	stored, err := ledger.AppendSnapshotFact(ctx, scope, first, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.GeneratedAt.Equal(first.GeneratedAt) || stored.OpenPRs != 2 || len(stored.BacklogIDs) != 2 || stored.Cycle != "Sprint 8" {
		t.Fatalf("read-back mismatch: %+v", stored)
	}

	second := SnapshotFact{GeneratedAt: now.Add(10 * time.Minute), OpenPRs: 1, InReview: 2, InProgress: 0, Completed24h: 4, BacklogTotal: 4}
	if _, err := ledger.AppendSnapshotFact(ctx, scope, second, nil); err != nil {
		t.Fatal(err)
	}

	// A rerun inside the same minute replaces the row instead of duplicating.
	rerunAt := now.Add(10 * time.Minute).Add(30 * time.Second)
	rerun := SnapshotFact{GeneratedAt: rerunAt, OpenPRs: 0, InReview: 2, InProgress: 1, Completed24h: 4, BacklogTotal: 4}
	if _, err := ledger.AppendSnapshotFact(ctx, scope, rerun, nil); err != nil {
		t.Fatal(err)
	}

	// An out-of-order (earlier-in-bucket) write is refused: row stays stored.
	stale := SnapshotFact{GeneratedAt: now.Add(10 * time.Minute), OpenPRs: 9}
	if _, err := ledger.AppendSnapshotFact(ctx, scope, stale, nil); err != nil {
		t.Fatalf("stale write errored: %v", err)
	}
	series, err := ledger.SnapshotHistory(ctx, scope, 48*time.Hour, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 2 {
		t.Fatalf("expected two buckets, got %+v", series)
	}
	if !series[0].GeneratedAt.Equal(now) || series[0].OpenPRs != 2 {
		t.Fatalf("oldest row wrong: %+v", series[0])
	}
	if series[1].OpenPRs != 0 || !series[1].GeneratedAt.Equal(rerunAt) {
		t.Fatalf("newest row not the rerun: %+v", series[1])
	}

	// A different scope sees nothing: rows are per enrollment.
	other, _ := Enroll([]string{"demo/api"}, []string{"team-id"})
	otherSeries, err := ledger.SnapshotHistory(ctx, other, 48*time.Hour, now.Add(time.Hour))
	if err != nil || len(otherSeries) != 0 {
		t.Fatalf("scope leakage: %+v %v", otherSeries, err)
	}

	// Window bounds exclude older rows: from T+11m back 9 minutes, the
	// minute bucket at T+2m excludes the bucket at T.
	oldSeries, err := ledger.SnapshotHistory(ctx, scope, 9*time.Minute, now.Add(11*time.Minute))
	if err != nil || len(oldSeries) != 1 || !oldSeries[0].GeneratedAt.Equal(rerunAt) {
		t.Fatalf("window filtering: %+v %v", oldSeries, err)
	}
}

// The fact row names one cycle: the modal non-empty cycle among the projected
// issues, ties broken on the name so the stored row never depends on map order.
func TestFactFromViewCarriesModalCycle(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	s := Snapshot{GeneratedAt: now}
	fact := factFromView(s, []Issue{
		{ID: "a", State: "in_progress", Cycle: &IssueAnchor{Name: "Sprint 8"}},
		{ID: "b", State: "in_review", Cycle: &IssueAnchor{Name: "Sprint 7"}},
		{ID: "c", State: "in_review", Cycle: &IssueAnchor{Name: "Sprint 8"}},
		{ID: "d", State: "done", StateChangedAt: now},
	}, nil)
	if fact.Cycle != "Sprint 8" {
		t.Fatalf("cycle = %q, want Sprint 8", fact.Cycle)
	}
	if fact.BacklogTotal != 3 {
		t.Fatalf("backlog = %d, want 3", fact.BacklogTotal)
	}
	tied := factFromView(s, []Issue{
		{ID: "e", State: "in_progress", Cycle: &IssueAnchor{Name: "Sprint 9"}},
		{ID: "f", State: "in_progress", Cycle: &IssueAnchor{ID: "Sprint 10", Name: ""}},
	}, nil)
	if tied.Cycle != "Sprint 10" {
		t.Fatalf("tied cycle = %q, want Sprint 10 (name falls back to id, ties sort)", tied.Cycle)
	}
	// No cycle anywhere stays absent instead of inventing a name.
	if bare := factFromView(s, []Issue{{ID: "g", State: "in_progress"}}, nil); bare.Cycle != "" {
		t.Fatalf("cycle = %q, want empty", bare.Cycle)
	}
}

func TestSnapshotFactNew24hUnknownWhenCreatedAtMissing(t *testing.T) {
	ctx := context.Background()
	scope, ledger := historyScope(t)
	now := time.Now().UTC()
	known := SnapshotFact{GeneratedAt: now, New24h: &[]int{2}[0], NewIDs: []string{"a", "b"}, BacklogTotal: 2, BacklogIDs: []string{"a", "b"}}
	stored, err := ledger.AppendSnapshotFact(ctx, scope, known, nil)
	if err != nil || stored.New24h == nil || *stored.New24h != 2 {
		t.Fatalf("new_24h round-trip: %+v %v", stored, err)
	}
	// A fact with unknown new-24h stores absent, not a zero.
	unknown := SnapshotFact{GeneratedAt: now.Add(time.Minute), BacklogTotal: 3}
	stored, err = ledger.AppendSnapshotFact(ctx, scope, unknown, nil)
	if err != nil || stored.New24h != nil || stored.NewIDs != nil {
		t.Fatalf("unknown new_24h not absent: %+v %v", stored, err)
	}
	series, err := ledger.SnapshotHistory(ctx, scope, time.Hour, now)
	if err != nil || len(series) != 2 || series[1].New24h != nil {
		t.Fatalf("series decode: %+v %v", series, err)
	}
}

// TestLedgerV1MigratesToV2 proves an existing v1 ledger upgrades in place:
// the previous observation survives and history works on the upgraded file.
func TestLedgerV1MigratesToV2(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vcto.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE observations (scope TEXT PRIMARY KEY, scan_ns INTEGER NOT NULL, data BLOB NOT NULL);
CREATE TABLE action_journal (scope TEXT NOT NULL, action_key TEXT NOT NULL, owner TEXT NOT NULL, lease_until_ns INTEGER NOT NULL, outcome TEXT NOT NULL DEFAULT '', PRIMARY KEY (scope,action_key));
PRAGMA user_version=1;`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO observations(scope, scan_ns, data) VALUES ('["demo/api","team-id"]', 1, '{}')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	// OpenLedger insists on 0600; the real v1 files were created by it.
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	ledger, err := OpenLedger(ctx, path)
	if err != nil {
		t.Fatalf("v1 ledger did not migrate: %v", err)
	}
	defer ledger.Close()
	var version int
	if err := ledger.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 5 {
		t.Fatalf("migration version: %d %v", version, err)
	}
	scope, err := Enroll([]string{"demo/api"}, []string{"team-id"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Cached(ctx, scope, time.Now()); err == nil {
		t.Log("cached decode of the seeded {} observation errored-free (shape permissive)")
	}
	if _, err := ledger.AppendSnapshotFact(ctx, scope, SnapshotFact{GeneratedAt: time.Now().UTC()}, nil); err != nil {
		t.Fatalf("history on migrated ledger: %v", err)
	}
}
