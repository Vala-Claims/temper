package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const reviewRecoveryPrefix = "review-report-recovery:"

// reviewRecovery is a bounded, durable request for one replacement review at
// one head. The stable key and job ID make repeated merge scans idempotent.
type reviewRecovery struct {
	Version     int       `json:"version"`
	Repo        string    `json:"repo"`
	PR          int       `json:"pr"`
	Head        string    `json:"head"`
	SourceRun   string    `json:"source_run,omitempty"`
	JobID       string    `json:"job_id"`
	Reason      string    `json:"reason"`
	RequestedAt time.Time `json:"requested_at"`
}

func reviewRecoveryKey(repo string, pr int, head string) string {
	return fmt.Sprintf("%s%s#%d:%s", reviewRecoveryPrefix, strings.ToLower(repo), pr, head)
}

func reviewRecoveryJobID(repo string, pr int, head string) string {
	j := PRJob{Action: "review", Number: pr, Head: head}
	return j.fullReview(repo).ID + ":report-recovery1"
}

func newReviewRecovery(repo string, pr int, head, sourceRun, reason string, now time.Time) (reviewRecovery, error) {
	r := reviewRecovery{
		Version: 1, Repo: repo, PR: pr, Head: head, SourceRun: sourceRun,
		JobID: reviewRecoveryJobID(repo, pr, head), Reason: strings.TrimSpace(reason), RequestedAt: now.UTC(),
	}
	if _, err := Enroll([]string{repo}, []string{"pr-publish"}); err != nil || pr < 1 || !gitHubHead.MatchString(head) || r.Reason == "" || now.IsZero() {
		return reviewRecovery{}, fmt.Errorf("invalid review recovery request")
	}
	return r, nil
}

func decodeReviewRecovery(data string, repo string, pr int, head string) (reviewRecovery, error) {
	var r reviewRecovery
	if json.Unmarshal([]byte(data), &r) != nil || r.Version != 1 || !strings.EqualFold(r.Repo, repo) || r.PR != pr || r.Head != head ||
		r.JobID != reviewRecoveryJobID(repo, pr, head) || strings.TrimSpace(r.Reason) == "" || r.RequestedAt.IsZero() {
		return reviewRecovery{}, fmt.Errorf("invalid stored review recovery")
	}
	return r, nil
}

// requestReviewRecovery queues at most one replacement review per PR head.
// Once that recovery has run, another damaged admission at the same head stays
// blocked for inspection instead of creating an unbounded review loop.
func (l *Ledger) requestReviewRecovery(ctx context.Context, repo string, pr int, head, sourceRun, reason string, now time.Time) (reviewRecovery, bool, error) {
	r, err := newReviewRecovery(repo, pr, head, sourceRun, reason, now)
	if err != nil {
		return reviewRecovery{}, false, err
	}
	scope, _ := Enroll([]string{repo}, []string{"pr-publish"})
	data, err := json.Marshal(r)
	if err != nil {
		return reviewRecovery{}, false, err
	}
	result, err := l.db.ExecContext(ctx, `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns,outcome_ns) VALUES (?,?,?,0,?,?,?)
		ON CONFLICT(scope,action_key) DO NOTHING`, scope.key(), reviewRecoveryKey(repo, pr, head), "merge", string(data), now.UnixNano(), now.UnixNano())
	if err != nil {
		return reviewRecovery{}, false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return reviewRecovery{}, false, err
	}
	if n == 1 {
		return r, true, nil
	}
	var stored string
	if err := l.db.QueryRowContext(ctx, `SELECT outcome FROM action_journal WHERE scope=? AND action_key=?`, scope.key(), reviewRecoveryKey(repo, pr, head)).Scan(&stored); err != nil {
		return reviewRecovery{}, false, err
	}
	storedRecovery, err := decodeReviewRecovery(stored, repo, pr, head)
	return storedRecovery, false, err
}

func (l *Ledger) reviewRecoveries(ctx context.Context, repo string) ([]reviewRecovery, error) {
	scope, err := Enroll([]string{repo}, []string{"pr-publish"})
	if err != nil {
		return nil, err
	}
	rows, err := l.db.QueryContext(ctx, `SELECT outcome FROM action_journal WHERE scope=? AND action_key LIKE ? ORDER BY created_ns ASC`, scope.key(), reviewRecoveryPrefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reviewRecovery
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var header struct {
			Repo string `json:"repo"`
			PR   int    `json:"pr"`
			Head string `json:"head"`
		}
		if json.Unmarshal([]byte(data), &header) != nil || !strings.EqualFold(header.Repo, repo) {
			return nil, fmt.Errorf("invalid stored review recovery")
		}
		r, err := decodeReviewRecovery(data, repo, header.PR, header.Head)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// reviewRecoveryJobs synthesizes dispatch work without writing the watcher's
// checkpoint. Live PR validation still runs before any launch. A valid admitted
// report satisfies a pending request, while an existing claim is replayed as
// already_reserved rather than launched again.
func (l *Ledger) reviewRecoveryJobs(ctx context.Context, checkpoint prCheckpoint, claimed map[string]DispatchClaim, now time.Time) ([]PRJob, error) {
	recoveries, err := l.reviewRecoveries(ctx, checkpoint.Repo)
	if err != nil {
		return nil, err
	}
	var jobs []PRJob
	for _, r := range recoveries {
		snapshot, ok := checkpoint.PRs[r.PR]
		if !ok {
			continue
		}
		j := PRJob{ID: r.JobID, Action: "review", Number: r.PR, Head: r.Head, ObservedAt: now}
		if !j.current(snapshot, now) {
			continue
		}
		if _, exists := claimed[j.ID]; exists {
			jobs = append(jobs, j)
			continue
		}
		a, _, found, admissionErr := l.latestReviewAdmission(ctx, checkpoint.Repo, r.PR)
		if admissionErr == nil && found && a.Head == r.Head {
			continue
		}
		var unavailable *admittedReviewReportError
		if admissionErr != nil && !errors.As(admissionErr, &unavailable) {
			return nil, admissionErr
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}
