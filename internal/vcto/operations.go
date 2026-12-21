package vcto

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const operationsStaleAfter = 15 * time.Minute

// OperationsSource describes one local read model's observation time and
// freshness. Missing source files are reported as present=false; an absent
// timestamp is never fabricated.
type OperationsSource struct {
	Present    bool       `json:"present"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
	Stale      bool       `json:"stale"`
}

type OperationsSources struct {
	Watch  OperationsSource `json:"watch"`
	Ledger OperationsSource `json:"ledger"`
	Runs   OperationsSource `json:"runs"`
}

type OperationsQueue struct {
	Depth            int    `json:"depth"`
	OldestAgeSeconds *int64 `json:"oldest_age_seconds,omitempty"`
}

type OperationsOutcomes struct {
	Total     int `json:"total"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
	Executing int `json:"executing"`
	Other     int `json:"other"`
}

type OperationsReports struct {
	Available int `json:"available"`
	Missing   int `json:"missing"`
}

type OperationsLatency struct {
	Samples       int      `json:"samples"`
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P95Seconds    *float64 `json:"p95_seconds,omitempty"`
}

type OperationsUtilization struct {
	Active       int      `json:"active"`
	Capacity     int      `json:"capacity"`
	Percent      *float64 `json:"percent,omitempty"`
	FreshWorkers int      `json:"fresh_workers"`
	TotalWorkers int      `json:"total_workers"`
}

type OperationsCost struct {
	ObservedUSD *float64 `json:"observed_usd,omitempty"`
	KnownRuns   int      `json:"known_runs"`
	UnknownRuns int      `json:"unknown_runs"`
}

// OperationsMetrics is the read-only, time-windowed operations rollup attached
// to the dashboard snapshot. It never changes dispatch or worker state.
type OperationsMetrics struct {
	WindowSeconds     int64                  `json:"window_seconds"`
	StaleAfterSeconds int64                  `json:"stale_after_seconds"`
	Sources           OperationsSources      `json:"sources"`
	Stale             bool                   `json:"stale"`
	Queue             OperationsQueue        `json:"queue"`
	ActiveClaims      int                    `json:"active_claims"`
	DistinctPRs       int                    `json:"distinct_prs"`
	Runs              OperationsOutcomes     `json:"runs"`
	Reports           OperationsReports      `json:"reports"`
	Latency           OperationsLatency      `json:"latency"`
	Utilization       *OperationsUtilization `json:"utilization,omitempty"`
	ObservedCost      OperationsCost         `json:"observed_cost"`
}

// OperationWatchJob is a current job from the PR watcher checkpoint. The
// loader has already applied prSnapshot currentness; BuildOperationsMetrics
// only needs identity, PR number, action and observation time.
type OperationWatchJob struct {
	ID         string
	Repo       string
	Action     string
	PR         int
	ObservedAt time.Time
}

// OperationRun is one Temper run row plus the optional local evidence used by
// operations metrics. Costs are only populated from an explicitly observed
// cost field in run events; tokens are never converted into estimated billing.
type OperationRun struct {
	ID            string
	Goal          string
	State         string
	Workspace     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	CostUSD       *float64
	ReportPresent *bool
}

type OperationsInput struct {
	WatchPresent    bool
	WatchObservedAt time.Time
	WatchRepo       string
	WatchJobs       []OperationWatchJob
	Claims          []DispatchClaim
	RunsPresent     bool
	RunsObservedAt  time.Time
	Runs            []OperationRun
	Workers         []WorkerSummary
}

var prRunGoal = regexp.MustCompile(`^PR ([A-Za-z0-9-]+/[A-Za-z0-9_.-]+)#([0-9]+)\.`)

func parsePRRun(goal string) (repo string, number int, ok bool) {
	m := prRunGoal.FindStringSubmatch(strings.TrimSpace(goal))
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return strings.ToLower(m[1]), n, true
}

func isReviewRun(goal string) bool {
	return strings.Contains(goal, "Review the full PR diff") ||
		strings.Contains(goal, "Review only the delta from the previous head")
}

func operationSource(present bool, observed time.Time, now time.Time, staleAfter time.Duration) OperationsSource {
	s := OperationsSource{Present: present}
	if observed.IsZero() {
		return s
	}
	t := observed.UTC()
	s.ObservedAt = &t
	s.Stale = t.After(now) || now.Sub(t) > staleAfter
	return s
}

func roundMetric(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func sameOperationKey(repo, job string) string {
	return strings.ToLower(strings.TrimSpace(repo)) + "\x00" + strings.TrimSpace(job)
}

func samePRKey(repo string, number int) string {
	return strings.ToLower(strings.TrimSpace(repo)) + "#" + strconv.Itoa(number)
}

// BuildOperationsMetrics computes the snapshot rollup at a fixed clock. It is
// pure so tests can pin time, replay failures/retries and assert repeated
// previews or polls never inflate run counts.
func BuildOperationsMetrics(now time.Time, window time.Duration, input OperationsInput) OperationsMetrics {
	now = now.UTC()
	if window <= 0 {
		window = 48 * time.Hour
	}
	since := now.Add(-window)
	metrics := OperationsMetrics{
		WindowSeconds:     int64(window.Seconds()),
		StaleAfterSeconds: int64(operationsStaleAfter.Seconds()),
		Sources: OperationsSources{
			Watch:  operationSource(input.WatchPresent, input.WatchObservedAt, now, operationsStaleAfter),
			Ledger: operationSource(true, latestClaimObservedAt(input.Claims), now, operationsStaleAfter),
			Runs:   operationSource(input.RunsPresent, input.RunsObservedAt, now, operationsStaleAfter),
		},
	}
	metrics.Stale = metrics.Sources.Watch.Stale || metrics.Sources.Ledger.Stale || metrics.Sources.Runs.Stale

	// Deduplicate watch jobs by repo+ID: a repeated checkpoint read or poll
	// must not count one queued job twice. The same key maps claims to PRs.
	watchJobs := make([]OperationWatchJob, 0, len(input.WatchJobs))
	seenWatch := map[string]bool{}
	watchByKey := map[string]OperationWatchJob{}
	for _, j := range input.WatchJobs {
		repo := j.Repo
		if repo == "" {
			repo = input.WatchRepo
		}
		k := sameOperationKey(repo, j.ID)
		if j.ID == "" || seenWatch[k] {
			continue
		}
		seenWatch[k] = true
		j.Repo = repo
		watchJobs = append(watchJobs, j)
		watchByKey[k] = j
	}
	claims := dedupeClaims(input.Claims)
	claimed := map[string]bool{}
	for _, c := range claims {
		claimed[sameOperationKey(c.Repo, c.Job)] = true
	}

	prs := map[string]bool{}
	queue := OperationsQueue{}
	var oldestAge int64
	haveAge := false
	for _, j := range watchJobs {
		if j.PR > 0 {
			prs[samePRKey(j.Repo, j.PR)] = true
		}
		if claimed[sameOperationKey(j.Repo, j.ID)] {
			continue
		}
		queue.Depth++
		if !j.ObservedAt.IsZero() && !j.ObservedAt.After(now) {
			age := int64(now.Sub(j.ObservedAt).Seconds())
			if age < 0 {
				age = 0
			}
			if !haveAge || age > oldestAge {
				oldestAge = age
				haveAge = true
			}
		}
	}
	if haveAge {
		queue.OldestAgeSeconds = &oldestAge
	}
	metrics.Queue = queue

	for _, c := range claims {
		if c.Held {
			metrics.ActiveClaims++
			if j, ok := watchByKey[sameOperationKey(c.Repo, c.Job)]; ok && j.PR > 0 {
				prs[samePRKey(j.Repo, j.PR)] = true
			}
		}
	}

	var durations []float64
	var costSum float64
	costKnown := false
	for _, r := range dedupeRuns(input.Runs) {
		repo, pr, ok := parsePRRun(r.Goal)
		if !ok || r.UpdatedAt.IsZero() || r.UpdatedAt.After(now) || r.UpdatedAt.Before(since) {
			continue
		}
		prs[samePRKey(repo, pr)] = true
		metrics.Runs.Total++
		switch r.State {
		case "completed":
			metrics.Runs.Completed++
		case "failed":
			metrics.Runs.Failed++
		case "cancelled":
			metrics.Runs.Cancelled++
		case "executing":
			metrics.Runs.Executing++
		default:
			metrics.Runs.Other++
		}
		if r.CostUSD != nil && !math.IsNaN(*r.CostUSD) && !math.IsInf(*r.CostUSD, 0) {
			costKnown = true
			metrics.ObservedCost.KnownRuns++
			costSum += *r.CostUSD
		} else {
			metrics.ObservedCost.UnknownRuns++
		}
		if isReviewRun(r.Goal) && r.State == "completed" {
			if r.ReportPresent != nil && *r.ReportPresent {
				metrics.Reports.Available++
			} else {
				metrics.Reports.Missing++
			}
		}
		if (r.State == "completed" || r.State == "failed" || r.State == "cancelled") &&
			!r.CreatedAt.IsZero() && !r.UpdatedAt.Before(r.CreatedAt) {
			durations = append(durations, r.UpdatedAt.Sub(r.CreatedAt).Seconds())
		}
	}
	metrics.DistinctPRs = len(prs)
	if costKnown {
		v := roundMetric(costSum)
		metrics.ObservedCost.ObservedUSD = &v
	}
	if len(durations) > 0 {
		sort.Float64s(durations)
		metrics.Latency.Samples = len(durations)
		var median float64
		if len(durations)%2 == 1 {
			median = durations[len(durations)/2]
		} else {
			median = (durations[len(durations)/2-1] + durations[len(durations)/2]) / 2
		}
		median = roundMetric(median)
		metrics.Latency.MedianSeconds = &median
		idx := int(math.Ceil(0.95*float64(len(durations)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(durations) {
			idx = len(durations) - 1
		}
		p95 := roundMetric(durations[idx])
		metrics.Latency.P95Seconds = &p95
	}
	if len(input.Workers) > 0 {
		heldByWorker := map[string]int{}
		for _, c := range claims {
			if c.Held {
				heldByWorker[strings.ToLower(c.Worker)]++
			}
		}
		u := &OperationsUtilization{TotalWorkers: len(input.Workers)}
		for _, w := range input.Workers {
			if !w.Fresh || w.Health != "ready" {
				continue
			}
			u.FreshWorkers++
			if w.Capacity <= 0 {
				continue
			}
			active := w.Active
			if active < 0 {
				active = 0
			}
			active += heldByWorker[strings.ToLower(w.ID)]
			if active > w.Capacity {
				active = w.Capacity
			}
			u.Active += active
			u.Capacity += w.Capacity
		}
		if u.Capacity > 0 {
			p := roundMetric(float64(u.Active) / float64(u.Capacity) * 100)
			u.Percent = &p
		}
		metrics.Utilization = u
	}
	return metrics
}

func latestClaimObservedAt(claims []DispatchClaim) time.Time {
	var latest time.Time
	for _, c := range claims {
		if c.HeldSince.After(latest) {
			latest = c.HeldSince
		}
	}
	return latest
}

func dedupeClaims(claims []DispatchClaim) []DispatchClaim {
	seen := map[string]bool{}
	out := make([]DispatchClaim, 0, len(claims))
	for _, c := range claims {
		k := sameOperationKey(c.Repo, c.Job)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

func dedupeRuns(runs []OperationRun) []OperationRun {
	seen := map[string]bool{}
	out := make([]OperationRun, 0, len(runs))
	for _, r := range runs {
		if r.ID != "" {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
		}
		out = append(out, r)
	}
	return out
}

func (m OperationsMetrics) String() string {
	return fmt.Sprintf("queue=%d claims=%d prs=%d runs=%d", m.Queue.Depth, m.ActiveClaims, m.DistinctPRs, m.Runs.Total)
}
