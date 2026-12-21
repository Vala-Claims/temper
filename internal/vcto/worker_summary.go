package vcto

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// WorkerSummary is the compact, operator-readable projection of one worker
// status for the dashboard snapshot. It carries only observable facts,
// never inferred policy decisions — the dispatch preview remains the
// authority on whether a specific job can be launched.
type WorkerSummary struct {
	ID               string    `json:"id"`
	Identity         string    `json:"identity"`
	Agent            string    `json:"agent"`
	Provider         string    `json:"provider"`
	Health           string    `json:"health"`
	Roles            []string  `json:"roles"`
	Repos            []string  `json:"repos"`
	Capacity         int       `json:"capacity"`
	Active           int       `json:"active"`
	RemainingPercent *int      `json:"remaining_percent,omitempty"`
	ResetsAt         time.Time `json:"resets_at,omitempty"`
	PausedUntil      time.Time `json:"paused_until,omitempty"`
	Fresh            bool      `json:"fresh"`
}

// SummarizeWorkers projects a worker inventory into the WorkerSummary list
// included in the dashboard snapshot. It is a pure read: no quota apply, no
// routing decision, no mutation. The lowest remaining-percent window wins
// for display so operators see the most-constrained quota per worker.
func SummarizeWorkers(workers []WorkerStatus, now time.Time) []WorkerSummary {
	out := make([]WorkerSummary, 0, len(workers))
	for _, w := range workers {
		summary := WorkerSummary{
			ID:       w.ID,
			Identity: w.Identity,
			Agent:    w.Agent,
			Provider: w.Provider,
			Health:   w.Health,
			Roles:    append([]string{}, w.Roles...),
			Repos:    append([]string{}, w.Repos...),
			Capacity: w.Capacity,
			Active:   w.Active,
		}
		if !w.PauseUntil.IsZero() && w.PauseUntil.After(now) {
			summary.PausedUntil = w.PauseUntil.UTC()
		}
		if w.ValidForSeconds > 0 && !w.ObservedAt.IsZero() && !w.ObservedAt.After(now) && now.Before(w.ObservedAt.Add(time.Duration(w.ValidForSeconds)*time.Second)) {
			summary.Fresh = true
		}
		var tightest *QuotaWindow
		for i := range w.Quotas {
			q := &w.Quotas[i]
			if q.RemainingPercent == nil {
				continue
			}
			if tightest == nil || *q.RemainingPercent < *tightest.RemainingPercent {
				tightest = q
			}
		}
		if tightest != nil {
			v := *tightest.RemainingPercent
			summary.RemainingPercent = &v
			if !tightest.ResetsAt.IsZero() {
				summary.ResetsAt = tightest.ResetsAt.UTC()
			}
		}
		sort.Strings(summary.Roles)
		sort.Strings(summary.Repos)
		out = append(out, summary)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ReadWorkerInventory decodes a dispatch worker inventory JSON file and
// returns the worker list. Reuses the same schema the dispatch preview
// already consumes so operators maintain one inventory file.
func ReadWorkerInventory(r io.Reader) ([]WorkerStatus, error) {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var wrapper struct {
		Workers []WorkerStatus  `json:"workers"`
		Request json.RawMessage `json:"request,omitempty"`
	}
	if err := d.Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("decode worker inventory: %w", err)
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("worker inventory must contain exactly one JSON value")
		}
		return nil, fmt.Errorf("decode worker inventory trailing data: %w", err)
	}
	if wrapper.Workers == nil {
		return nil, fmt.Errorf("inventory requires a workers array")
	}
	seen := map[string]bool{}
	for _, w := range wrapper.Workers {
		if !teamPattern.MatchString(w.ID) {
			return nil, fmt.Errorf("invalid worker ID %q", w.ID)
		}
		key := strings.ToLower(w.ID)
		if seen[key] {
			return nil, fmt.Errorf("duplicate worker ID %q", w.ID)
		}
		seen[key] = true
	}
	return wrapper.Workers, nil
}
