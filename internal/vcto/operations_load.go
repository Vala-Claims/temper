package vcto

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// OperationsLoadOptions names the optional local sources for operations
// metrics. Missing files are reported as absent sources; malformed files are
// errors, never silently converted into zeroes.
type OperationsLoadOptions struct {
	WatchPath  string
	RunsDBPath string
	Claims     []DispatchClaim
	Workers    []WorkerSummary
}

// DefaultOperationsWatchPath is the standard headless watch checkpoint path.
func DefaultOperationsWatchPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "temper", "vcto", "pr-watch.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "temper", "vcto", "pr-watch.json")
}

// LoadOperationsMetrics reads local watch, ledger and run-store evidence and
// computes metrics at now. It performs no writes, provider calls or dispatch.
func LoadOperationsMetrics(ctx context.Context, now time.Time, window time.Duration, opts OperationsLoadOptions) (OperationsMetrics, error) {
	watchPresent, watchObserved, watchRepo, watchJobs, err := loadOperationsWatch(opts.WatchPath, now)
	if err != nil {
		return OperationsMetrics{}, err
	}
	runsPresent, runsObserved, runs, err := loadOperationsRuns(ctx, opts.RunsDBPath, now.Add(-window), now)
	if err != nil {
		return OperationsMetrics{}, err
	}
	return BuildOperationsMetrics(now, window, OperationsInput{
		WatchPresent:    watchPresent,
		WatchObservedAt: watchObserved,
		WatchRepo:       watchRepo,
		WatchJobs:       watchJobs,
		Claims:          opts.Claims,
		RunsPresent:     runsPresent,
		RunsObservedAt:  runsObserved,
		Runs:            runs,
		Workers:         opts.Workers,
	}), nil
}

func loadOperationsWatch(path string, now time.Time) (present bool, observed time.Time, repo string, jobs []OperationWatchJob, err error) {
	if strings.TrimSpace(path) == "" {
		return false, time.Time{}, "", nil, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, time.Time{}, "", nil, nil
	}
	if err != nil {
		return false, time.Time{}, "", nil, fmt.Errorf("read watch checkpoint: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var cp prCheckpoint
	if err := dec.Decode(&cp); err != nil {
		return false, time.Time{}, "", nil, fmt.Errorf("decode watch checkpoint: %w", err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			return false, time.Time{}, "", nil, fmt.Errorf("watch checkpoint must contain one JSON value")
		}
		return false, time.Time{}, "", nil, fmt.Errorf("decode watch checkpoint trailing data: %w", err)
	}
	if cp.Version != 1 || strings.TrimSpace(cp.Repo) == "" || cp.PRs == nil {
		return false, time.Time{}, "", nil, fmt.Errorf("incompatible watch checkpoint")
	}
	observed = cp.LastChange
	for _, j := range cp.Jobs {
		if j.ID == "" || j.Number < 1 || prGoals[j.Action] == "" || !gitHubHead.MatchString(j.Head) ||
			(j.Action == "incremental" && !gitHubHead.MatchString(j.Previous)) {
			return false, time.Time{}, "", nil, fmt.Errorf("invalid watch checkpoint job")
		}
		if !j.current(cp.PRs[j.Number], now) {
			continue
		}
		jobs = append(jobs, OperationWatchJob{
			ID: j.ID, Repo: cp.Repo, Action: j.Action, PR: j.Number, ObservedAt: j.ObservedAt,
		})
		if j.ObservedAt.After(observed) {
			observed = j.ObservedAt
		}
	}
	return true, observed, cp.Repo, jobs, nil
}

func loadOperationsRuns(ctx context.Context, path string, since, now time.Time) (present bool, observed time.Time, runs []OperationRun, err error) {
	if strings.TrimSpace(path) == "" {
		return false, time.Time{}, nil, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, time.Time{}, nil, nil
	}
	if err != nil {
		return false, time.Time{}, nil, fmt.Errorf("stat run store: %w", err)
	}
	if !info.Mode().IsRegular() {
		return false, time.Time{}, nil, fmt.Errorf("run store must be a regular file")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false, time.Time{}, nil, err
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return false, time.Time{}, nil, fmt.Errorf("open run store: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.QueryContext(ctx, `SELECT id, goal, state, workspace, created_at, updated_at FROM runs ORDER BY created_at`)
	if err != nil {
		return false, time.Time{}, nil, fmt.Errorf("read runs: %w", err)
	}
	type rawRun struct {
		id, goal, state, workspace, created, updated string
	}
	var raw []rawRun
	for rows.Next() {
		var r rawRun
		if err := rows.Scan(&r.id, &r.goal, &r.state, &r.workspace, &r.created, &r.updated); err != nil {
			rows.Close()
			return false, time.Time{}, nil, fmt.Errorf("scan run: %w", err)
		}
		raw = append(raw, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, time.Time{}, nil, err
	}
	rows.Close()
	for _, r := range raw {
		created, err := time.Parse(time.RFC3339Nano, r.created)
		if err != nil {
			return false, time.Time{}, nil, fmt.Errorf("run %s created_at: %w", r.id, err)
		}
		updated, err := time.Parse(time.RFC3339Nano, r.updated)
		if err != nil {
			return false, time.Time{}, nil, fmt.Errorf("run %s updated_at: %w", r.id, err)
		}
		if updated.After(observed) {
			observed = updated
		}
		if updated.Before(since) || updated.After(now) {
			continue
		}
		if _, _, ok := parsePRRun(r.goal); !ok {
			continue
		}
		cost, err := loadRunCost(ctx, db, r.id)
		if err != nil {
			return false, time.Time{}, nil, err
		}
		op := OperationRun{
			ID: r.id, Goal: r.goal, State: r.state, Workspace: r.workspace,
			CreatedAt: created.UTC(), UpdatedAt: updated.UTC(), CostUSD: cost,
		}
		if isReviewRun(r.goal) {
			present := reportFilePresent(r.workspace)
			op.ReportPresent = &present
		}
		runs = append(runs, op)
	}
	return true, observed, runs, nil
}

func loadRunCost(ctx context.Context, db *sql.DB, runID string) (*float64, error) {
	rows, err := db.QueryContext(ctx, `SELECT data FROM events WHERE run_id=? ORDER BY sequence ASC`, runID)
	if err != nil {
		return nil, fmt.Errorf("read events for run %s: %w", runID, err)
	}
	defer rows.Close()
	var sum float64
	found := false
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if raw == "" || raw == "null" {
			continue
		}
		var v any
		if json.Unmarshal([]byte(raw), &v) != nil {
			continue
		}
		if cost, ok := findObservedCost(v); ok {
			sum += cost
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	return &sum, nil
}

func findObservedCost(v any) (float64, bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if strings.EqualFold(k, "cost_usd") || strings.EqualFold(k, "costUSD") {
				if n, ok := val.(float64); ok {
					return n, true
				}
			}
		}
		for _, val := range x {
			if n, ok := findObservedCost(val); ok {
				return n, true
			}
		}
	case []any:
		for _, item := range x {
			if n, ok := findObservedCost(item); ok {
				return n, true
			}
		}
	}
	return 0, false
}

func reportFilePresent(workspace string) bool {
	if strings.TrimSpace(workspace) == "" {
		return false
	}
	for _, name := range []string{"temper-pr-report.json", "temper-pr-report.md"} {
		info, err := os.Lstat(filepath.Join(workspace, name))
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return true
		}
	}
	return false
}
