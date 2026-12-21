package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// SnapshotFact is one durable history row: what the enrolled factory scope
// looked like at one sync. Append-only — rows are never rewritten except by
// a strictly newer sync inside the same minute bucket. The charts and the
// activity feed consume these rows; the counts mirror the live snapshot's
// own definitions (review/in-review, progress/in-progress, done within 24h)
// so a history point and a live view can be compared without translation.
// New24h is nil when any observed issue lacked a creation timestamp: an
// unknown new-issue count is absent, never zero.
type SnapshotFact struct {
	GeneratedAt  time.Time `json:"generated_at"`
	OpenPRs      int       `json:"open_prs"`
	InReview     int       `json:"in_review"`
	InProgress   int       `json:"in_progress"`
	Completed24h int       `json:"completed_24h"`
	BacklogTotal int       `json:"backlog_total"`
	New24h       *int      `json:"new_24h,omitempty"`

	// Cycle names the Linear cycle the scope's issues were filed against at
	// this sync: the modal non-empty cycle among the projected issues, empty
	// when none carried one. It scopes the burndown without a second read
	// path.
	Cycle string `json:"cycle,omitempty"`

	// OpenPRsByRepo breaks open PRs down per repository. Issue counts are
	// team-scoped — Linear issues belong to teams, not repositories — so
	// they stay scope-level on purpose.
	OpenPRsByRepo map[string]int `json:"open_prs_by_repo,omitempty"`

	// The identifiers behind each count, for the activity feed.
	ReviewIDs    []string `json:"review_ids,omitempty"`
	ProgressIDs  []string `json:"progress_ids,omitempty"`
	CompletedIDs []string `json:"completed_ids,omitempty"`
	BacklogIDs   []string `json:"backlog_ids,omitempty"`
	NewIDs       []string `json:"new_ids,omitempty"`

	Workers []WorkerSummary `json:"workers,omitempty"`
}

// snapshotHistoryBucket rounds a sync timestamp to the minute so re-running
// sync inside one minute replaces the row instead of duplicating it.
func snapshotHistoryBucket(at time.Time) time.Time {
	return at.Truncate(time.Minute)
}

// AppendSnapshotFact stores one history row for the scope and verifies the
// write by reading it back. A later sync inside the same minute bucket
// replaces the earlier row (dedup by scope+bucket); an earlier sync arriving
// after a newer one is refused, never retro-written. Returns the row as
// stored.
func (l *Ledger) AppendSnapshotFact(ctx context.Context, scope Enrollment, fact SnapshotFact, workers []WorkerSummary) (SnapshotFact, error) {
	if fact.GeneratedAt.IsZero() {
		return SnapshotFact{}, fmt.Errorf("history row requires generated_at")
	}
	fact.GeneratedAt = fact.GeneratedAt.UTC()
	fact.Workers = workers
	bucket := snapshotHistoryBucket(fact.GeneratedAt).UnixNano()
	s, err := marshalSnapshotFact(fact)
	if err != nil {
		return SnapshotFact{}, err
	}
	result, err := l.db.ExecContext(ctx, `INSERT INTO snapshot_history(bucket_ns, scope, generated_ns, data) VALUES (?,?,?,?)
ON CONFLICT(scope, bucket_ns) DO UPDATE SET generated_ns=excluded.generated_ns, data=excluded.data
WHERE excluded.generated_ns > snapshot_history.generated_ns`, bucket, scope.key(), fact.GeneratedAt.UnixNano(), s)
	if err != nil {
		return SnapshotFact{}, err
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		// A newer row for this bucket is already stored.
		stored, getErr := l.SnapshotHistory(ctx, scope, time.Minute, fact.GeneratedAt)
		if getErr != nil {
			return SnapshotFact{}, fmt.Errorf("history write was superseded but the stored row is unreadable: %w", getErr)
		}
		return stored[0], nil
	}
	// Read-back verification: the exit path never trusts the write alone.
	rows, err := l.SnapshotHistory(ctx, scope, time.Minute, fact.GeneratedAt)
	if err != nil {
		return SnapshotFact{}, fmt.Errorf("history write read-back failed: %w", err)
	}
	for _, row := range rows {
		if row.GeneratedAt.Equal(fact.GeneratedAt) {
			return row, nil
		}
	}
	return SnapshotFact{}, fmt.Errorf("history write did not read back for %s", fact.GeneratedAt.Format(time.RFC3339))
}

// SnapshotHistory returns the scope's fact rows oldest → newest inside the
// window. A fresh ledger returns an empty series, never zeroes.
func (l *Ledger) SnapshotHistory(ctx context.Context, scope Enrollment, window time.Duration, now time.Time) ([]SnapshotFact, error) {
	if window <= 0 {
		return nil, fmt.Errorf("history window must be positive")
	}
	from := snapshotHistoryBucket(now.Add(-window)).UnixNano()
	rows, err := l.db.QueryContext(ctx, `SELECT data FROM snapshot_history WHERE scope=? AND bucket_ns >= ? ORDER BY bucket_ns ASC, generated_ns ASC`, scope.key(), from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	series := []SnapshotFact{}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		fact, err := unmarshalSnapshotFact(data)
		if err != nil {
			return nil, fmt.Errorf("stored history row is not readable: %w", err)
		}
		series = append(series, fact)
	}
	return series, rows.Err()
}

func marshalSnapshotFact(fact SnapshotFact) ([]byte, error) {
	if fact.GeneratedAt.IsZero() {
		return nil, fmt.Errorf("history row requires generated_at")
	}
	return json.Marshal(fact)
}

func unmarshalSnapshotFact(data []byte) (SnapshotFact, error) {
	var fact SnapshotFact
	if err := json.Unmarshal(data, &fact); err != nil {
		return SnapshotFact{}, err
	}
	fact.GeneratedAt = fact.GeneratedAt.UTC()
	return fact, nil
}
