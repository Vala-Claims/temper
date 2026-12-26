package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// Evidence journals for performance scoring. All rows are controller-written
// compact records of verified outcomes; the scorer never reads worker prose.
const (
	prVerifyScope       = "pr-verify"
	prRecheckScope      = "pr-recheck"
	prMergeOutcomeScope = "pr-merge-outcome"
)

// performanceVerify records one remediation attempt's independently verified
// outcome. Retries journal under their own run IDs and count separately.
type performanceVerify struct {
	Repo     string    `json:"repo"`
	PR       int       `json:"pr"`
	Run      string    `json:"run"`
	Fixer    string    `json:"fixer"`
	Head     string    `json:"head"`
	State    string    `json:"state"`
	Eligible bool      `json:"eligible"`
	At       time.Time `json:"at"`
}

// performanceMerge records one verified successful merge to the base branch.
// Worker attribution is derived from review/verify evidence at the same head.
type performanceMerge struct {
	Repo        string    `json:"repo"`
	PR          int       `json:"pr"`
	Head        string    `json:"head"`
	MergeCommit string    `json:"merge_commit"`
	At          time.Time `json:"at"`
}

// performanceRecheck records one recheck's per-finding resolution aggregate.
type performanceRecheck struct {
	Repo         string    `json:"repo"`
	PR           int       `json:"pr"`
	Run          string    `json:"run"`
	Reviewer     string    `json:"reviewer"`
	Head         string    `json:"head"`
	Findings     int       `json:"findings"`
	Resolved     int       `json:"resolved"`
	Unresolved   int       `json:"unresolved"`
	Regressed    int       `json:"regressed"`
	Unverifiable int       `json:"unverifiable"`
	At           time.Time `json:"at"`
}

// performanceReview is one controller-admitted review or recheck report.
type performanceReview struct {
	Reviewer  string    `json:"reviewer"`
	Repo      string    `json:"repo"`
	PR        int       `json:"pr"`
	Head      string    `json:"head"`
	Findings  int       `json:"findings"`
	Admitted  time.Time `json:"admitted"`
	HasCounts bool      `json:"-"`
}

func (l *Ledger) journalPerformance(ctx context.Context, scope, key string, record any, at time.Time) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = l.db.ExecContext(ctx, `INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns) VALUES (?,?,?,0,?,?) ON CONFLICT(scope,action_key) DO NOTHING`,
		scope, key, "dispatch", string(data), at.UnixNano())
	return err
}

type performanceRow struct {
	outcome   string
	createdNS int64
}

func (l *Ledger) performanceRows(ctx context.Context, scope, prefix string) ([]performanceRow, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT outcome, created_ns FROM action_journal WHERE scope=? AND action_key LIKE ? ORDER BY created_ns ASC, action_key ASC`, scope, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []performanceRow
	for rows.Next() {
		var r performanceRow
		if err := rows.Scan(&r.outcome, &r.createdNS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PerformanceReviews returns every admitted review/recheck report with a
// findings count. Rows written before counts were journaled surface with
// HasCounts false so the scorer can report them as missing data.
func (l *Ledger) PerformanceReviews(ctx context.Context) ([]performanceReview, error) {
	// Admissions are scoped per repository; scan the action-key prefix across
	// every scope so a multi-repository ledger scores all of its evidence.
	rows, err := l.db.QueryContext(ctx, `SELECT outcome, created_ns FROM action_journal WHERE action_key LIKE 'review:%' ORDER BY created_ns ASC, action_key ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []performanceReview{}
	for rows.Next() {
		var outcome string
		var created int64
		if err := rows.Scan(&outcome, &created); err != nil {
			return nil, err
		}
		var a reviewAdmission
		if json.Unmarshal([]byte(outcome), &a) != nil || a.Reviewer == "" || !gitHubHead.MatchString(a.Head) || a.PR < 1 {
			continue
		}
		r := performanceReview{Reviewer: a.Reviewer, Repo: a.Repo, PR: a.PR, Head: a.Head,
			Admitted: a.AcceptedAt, HasCounts: a.FindingsCount != nil}
		if a.FindingsCount != nil {
			r.Findings = *a.FindingsCount
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PerformanceVerifies returns the remediation verification records.
func (l *Ledger) PerformanceVerifies(ctx context.Context) ([]performanceVerify, error) {
	rows, err := l.performanceRows(ctx, prVerifyScope, "verify:")
	if err != nil {
		return nil, err
	}
	out := make([]performanceVerify, 0, len(rows))
	for _, r := range rows {
		var v performanceVerify
		if json.Unmarshal([]byte(r.outcome), &v) != nil || v.Fixer == "" || v.PR < 1 || v.At.IsZero() {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// PerformanceMerges returns the verified successful merge outcomes.
func (l *Ledger) PerformanceMerges(ctx context.Context) ([]performanceMerge, error) {
	rows, err := l.performanceRows(ctx, prMergeOutcomeScope, "merged:")
	if err != nil {
		return nil, err
	}
	out := make([]performanceMerge, 0, len(rows))
	for _, r := range rows {
		var m performanceMerge
		if json.Unmarshal([]byte(r.outcome), &m) != nil || m.Repo == "" || m.PR < 1 || !gitHubHead.MatchString(m.Head) ||
			!gitHubHead.MatchString(m.MergeCommit) || m.At.IsZero() {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// PerformanceRechecks returns the recheck resolution aggregates.
func (l *Ledger) PerformanceRechecks(ctx context.Context) ([]performanceRecheck, error) {
	rows, err := l.performanceRows(ctx, prRecheckScope, "recheck:")
	if err != nil {
		return nil, err
	}
	out := make([]performanceRecheck, 0, len(rows))
	for _, r := range rows {
		var c performanceRecheck
		if json.Unmarshal([]byte(r.outcome), &c) != nil || c.Reviewer == "" || c.PR < 1 || c.At.IsZero() {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// TaskPerformance aggregates one worker's results for one task type.
type TaskPerformance struct {
	Task                 string     `json:"task"`
	Samples              int        `json:"samples"`
	FirstObservedAt      *time.Time `json:"first_observed_at,omitempty"`
	LastObservedAt       *time.Time `json:"last_observed_at,omitempty"`
	ValidatedReports     int        `json:"validated_reports,omitempty"`
	FindingsReported     int        `json:"findings_reported,omitempty"`
	AcceptedFixes        int        `json:"accepted_fixes,omitempty"`
	MergedPRs            int        `json:"merged_prs,omitempty"`
	Regressions          int        `json:"regressions,omitempty"`
	Inconclusive         int        `json:"inconclusive"`
	Completed            int        `json:"completed"`
	Failed               int        `json:"failed"`
	Cancelled            int        `json:"cancelled"`
	MedianLatencySeconds *float64   `json:"median_latency_seconds,omitempty"`
	ObservedCostUSD      *float64   `json:"observed_cost_usd,omitempty"`
	CostSamples          int        `json:"cost_samples"`
	MissingCost          int        `json:"missing_cost"`
	Confidence           string     `json:"confidence"`

	latencies []float64 `json:"-"`
}

// WorkerPerformance is one worker's evidence-backed score card. Ranks are
// advisory suggestions only; the dispatch preview stays the operator's
// authority and nothing here can override a selection.
type WorkerPerformance struct {
	Worker       string            `json:"worker"`
	Identity     string            `json:"identity"`
	Agent        string            `json:"agent,omitempty"`
	Provider     string            `json:"provider,omitempty"`
	Eligible     bool              `json:"eligible"`
	GateFailures []string          `json:"gate_failures,omitempty"`
	Tasks        []TaskPerformance `json:"tasks,omitempty"`
	Rank         int               `json:"rank"`
	RankReason   string            `json:"rank_reason,omitempty"`
}

// rankPreference is one worker's opt-in dispatch ranking evidence: its
// overall rank plus the strongest medium/high-confidence task entry backing
// it. Workers without enough samples never appear.
type rankPreference struct {
	Rank       int
	Task       string
	Confidence string
	Samples    int
}

// buildRankPreferences extracts dispatch-usable rank preferences for one
// task ("review" or "remediation") from a performance report. A worker
// qualifies only when it is eligible, ranked, and its entry for that task —
// never another task's evidence — has confidence medium or high over at
// least minSamples samples (default 3). Pure and deterministic.
func buildRankPreferences(report PerformanceReport, task string, minSamples int) map[string]rankPreference {
	if minSamples <= 0 {
		minSamples = 3
	}
	out := map[string]rankPreference{}
	for _, w := range report.Workers {
		if !w.Eligible || w.Rank <= 0 {
			continue
		}
		for _, t := range w.Tasks {
			if t.Task != task || (t.Confidence != "medium" && t.Confidence != "high") {
				continue
			}
			if t.Samples >= minSamples {
				out[w.Worker] = rankPreference{Rank: w.Rank, Task: t.Task, Confidence: t.Confidence, Samples: t.Samples}
			}
			break
		}
	}
	return out
}

// PerformanceReport is the full advisory scoring output.
type PerformanceReport struct {
	WindowSeconds int64               `json:"window_seconds"`
	Advisory      bool                `json:"advisory"`
	Notes         []string            `json:"notes,omitempty"`
	Workers       []WorkerPerformance `json:"workers"`
}

// PerformanceInput carries the read-only evidence the pure scorer consumes.
type PerformanceInput struct {
	Workers  []WorkerSummary
	Claims   []DispatchClaim
	Runs     []OperationRun
	Reviews  []performanceReview
	Verifies []performanceVerify
	Rechecks []performanceRecheck
	Merges   []performanceMerge
}

func isRemediationRun(goal string) bool {
	return strings.Contains(goal, "single authorized finding")
}

func isReviewKindRun(goal string) bool {
	return isReviewRun(goal) || strings.Contains(goal, "prior actionable findings")
}

func runTask(goal string) string {
	switch {
	case isReviewKindRun(goal):
		return "review"
	case isRemediationRun(goal):
		return "remediation"
	default:
		return ""
	}
}

func medianLatency(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	s := slices.Clone(values)
	sort.Float64s(s)
	var m float64
	if len(s)%2 == 1 {
		m = s[len(s)/2]
	} else {
		m = (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	rounded := roundMetric(m)
	return &rounded
}

func taskConfidence(samples, missingCost, inconclusive int) string {
	switch {
	case samples >= 8 && missingCost == 0 && inconclusive == 0:
		return "high"
	case samples >= 3:
		return "medium"
	default:
		return "low"
	}
}

// BuildWorkerPerformance scores workers by verified outcomes, elapsed time and
// observed cost over a fixed window at a fixed clock. It is pure: identical
// inputs yield identical reports, and no suggestion overrides operator
// selection — the report is advisory data only.
func BuildWorkerPerformance(now time.Time, window time.Duration, input PerformanceInput) PerformanceReport {
	now = now.UTC()
	if window <= 0 {
		window = 168 * time.Hour
	}
	since := now.Add(-window)
	report := PerformanceReport{WindowSeconds: int64(window.Seconds()), Advisory: true, Notes: []string{}, Workers: []WorkerPerformance{}}
	inWindow := func(t time.Time) bool { return !t.IsZero() && !t.Before(since) && !t.After(now) }

	// Attribute merged PRs to the worker who reviewed or fixed the exact head.
	type mergeAttribution struct{ reviewer, fixer string }
	mergeAttrs := make([]mergeAttribution, len(input.Merges))
	for i, m := range input.Merges {
		if !inWindow(m.At) {
			continue
		}
		if r, ok := latestReviewForMerge(input.Reviews, m); ok {
			mergeAttrs[i].reviewer = r.Reviewer
		}
		if v, ok := latestVerifyForMerge(input.Verifies, m); ok {
			mergeAttrs[i].fixer = v.Fixer
		}
	}

	// Pre-scan every identity that any in-window evidence mentions so the
	// worker rows are allocated once; pointers taken afterwards stay valid.
	identities := []string{}
	known := map[string]bool{}
	addIdentity := func(identity string) {
		if strings.TrimSpace(identity) == "" || known[identity] {
			return
		}
		known[identity] = true
		identities = append(identities, identity)
	}
	for _, w := range input.Workers {
		addIdentity(w.Identity)
	}
	for _, r := range input.Reviews {
		if inWindow(r.Admitted) {
			addIdentity(r.Reviewer)
		}
	}
	for _, v := range input.Verifies {
		if inWindow(v.At) {
			addIdentity(v.Fixer)
		}
	}
	for _, c := range input.Rechecks {
		if inWindow(c.At) {
			addIdentity(c.Reviewer)
		}
	}
	for _, a := range mergeAttrs {
		addIdentity(a.reviewer)
		addIdentity(a.fixer)
	}
	inventory := map[string]bool{}
	for _, w := range input.Workers {
		if inventory[w.Identity] {
			continue
		}
		inventory[w.Identity] = true
		entry := WorkerPerformance{Worker: w.ID, Identity: w.Identity, Agent: w.Agent, Provider: w.Provider, Eligible: true}
		if strings.TrimSpace(w.Identity) == "" {
			entry.Eligible = false
			entry.GateFailures = append(entry.GateFailures, "missing worker identity")
		}
		if w.Health != "ready" {
			entry.Eligible = false
			entry.GateFailures = append(entry.GateFailures, "health is "+w.Health)
		}
		if !w.Fresh {
			entry.Eligible = false
			entry.GateFailures = append(entry.GateFailures, "inventory observation is stale")
		}
		report.Workers = append(report.Workers, entry)
	}
	unknown := []string{}
	for _, id := range identities {
		if !inventory[id] {
			unknown = append(unknown, id)
		}
	}
	slices.Sort(unknown)
	for _, id := range unknown {
		report.Workers = append(report.Workers, WorkerPerformance{Worker: "unknown:" + id, Identity: id,
			Eligible: false, GateFailures: []string{"no current inventory entry"}})
	}
	byIdentity := map[string]int{}
	for i := range report.Workers {
		byIdentity[report.Workers[i].Identity] = i
	}
	entryFor := func(identity string) *WorkerPerformance {
		return &report.Workers[byIdentity[identity]]
	}
	taskOf := func(entry *WorkerPerformance, task string) *TaskPerformance {
		for i := range entry.Tasks {
			if entry.Tasks[i].Task == task {
				return &entry.Tasks[i]
			}
		}
		entry.Tasks = append(entry.Tasks, TaskPerformance{Task: task})
		return &entry.Tasks[len(entry.Tasks)-1]
	}
	observe := func(t *TaskPerformance, at time.Time) {
		if t.FirstObservedAt == nil || at.Before(*t.FirstObservedAt) {
			ta := at
			t.FirstObservedAt = &ta
		}
		if t.LastObservedAt == nil || at.After(*t.LastObservedAt) {
			ta := at
			t.LastObservedAt = &ta
		}
	}
	addCost := func(t *TaskPerformance, cost *float64) {
		if cost != nil {
			sum := *cost
			if t.ObservedCostUSD != nil {
				sum += *t.ObservedCostUSD
			}
			rounded := roundMetric(sum)
			t.ObservedCostUSD = &rounded
			t.CostSamples++
		} else {
			t.MissingCost++
		}
	}

	runsByID := map[string]OperationRun{}
	for _, r := range input.Runs {
		if r.ID != "" {
			runsByID[r.ID] = r
		}
	}
	// Verified review and recheck reports, attributed to the reviewer.
	for _, r := range input.Reviews {
		if !inWindow(r.Admitted) {
			continue
		}
		e := entryFor(r.Reviewer)
		t := taskOf(e, "review")
		t.ValidatedReports++
		t.Samples++
		observe(t, r.Admitted)
		if !r.HasCounts {
			report.Notes = append(report.Notes, "review evidence for "+r.Reviewer+" predates findings counts")
		} else {
			t.FindingsReported += r.Findings
		}
	}
	// Independently verified remediation outcomes, attributed to the fixer.
	verifies := slices.Clone(input.Verifies)
	slices.SortFunc(verifies, func(a, b performanceVerify) int { return a.At.Compare(b.At) })
	for _, v := range verifies {
		if !inWindow(v.At) {
			continue
		}
		e := entryFor(v.Fixer)
		t := taskOf(e, "remediation")
		t.Samples++
		observe(t, v.At)
		if v.State == "passed" && v.Eligible {
			t.AcceptedFixes++
		} else {
			t.Inconclusive++
		}
	}
	// Recheck resolutions: regressions and unresolved fixes are attributed to
	// the PR's most recent verified fixer; unverifiable rechecks to the
	// reviewer who could not conclude.
	rechecks := slices.Clone(input.Rechecks)
	slices.SortFunc(rechecks, func(a, b performanceRecheck) int { return a.At.Compare(b.At) })
	for _, c := range rechecks {
		if !inWindow(c.At) {
			continue
		}
		if c.Regressed > 0 || c.Unresolved > 0 {
			var last *performanceVerify
			for i := range verifies {
				v := verifies[i]
				if v.Repo == c.Repo && v.PR == c.PR && !v.At.After(c.At) {
					last = &verifies[i]
				}
			}
			if last != nil {
				e := entryFor(last.Fixer)
				t := taskOf(e, "remediation")
				if c.Regressed > 0 {
					t.Regressions += c.Regressed
				}
				if c.Unresolved > 0 {
					t.Inconclusive += c.Unresolved
				}
			} else {
				report.Notes = append(report.Notes, fmt.Sprintf("recheck on %s#%d has no prior verified fix to attribute", c.Repo, c.PR))
			}
		}
		if c.Unverifiable > 0 {
			e := entryFor(c.Reviewer)
			t := taskOf(e, "review")
			t.Inconclusive += c.Unverifiable
		}
	}
	// Successful merges reward the reviewer and fixer at the exact merged head.
	for i, m := range input.Merges {
		if !inWindow(m.At) {
			continue
		}
		a := mergeAttrs[i]
		if a.reviewer == "" && a.fixer == "" {
			report.Notes = append(report.Notes, fmt.Sprintf("merge of %s#%d has no matching head review or verified fix", m.Repo, m.PR))
			continue
		}
		if a.reviewer != "" {
			t := taskOf(entryFor(a.reviewer), "review")
			t.MergedPRs++
		}
		if a.fixer != "" {
			t := taskOf(entryFor(a.fixer), "remediation")
			t.MergedPRs++
		}
	}
	// Dispatch claims joined to runs: outcomes, latency and observed cost.
	seenClaims := map[string]bool{}
	otherRuns := 0
	identityByWorker := map[string]string{}
	for _, w := range input.Workers {
		identityByWorker[w.ID] = w.Identity
	}
	for _, c := range dedupeClaims(input.Claims) {
		if c.Worker == "" || !c.HeldSinceKnown || !inWindow(c.HeldSince) || c.Outcome == "" {
			continue
		}
		state, runID, ok := strings.Cut(c.Outcome, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(c.Repo) + "\x00" + c.Job + "\x00" + c.Worker
		if seenClaims[key] {
			continue
		}
		seenClaims[key] = true
		run, hasRun := runsByID[runID]
		task := ""
		if hasRun {
			task = runTask(run.Goal)
		}
		if task == "" {
			otherRuns++
			continue
		}
		identity := identityByWorker[c.Worker]
		if identity == "" {
			report.Notes = append(report.Notes, "claim for worker "+c.Worker+" has no inventory entry")
			continue
		}
		t := taskOf(entryFor(identity), task)
		t.Samples++
		switch state {
		case "completed":
			t.Completed++
		case "failed":
			t.Failed++
			t.Inconclusive++
		case "cancelled":
			t.Cancelled++
			t.Inconclusive++
		}
		if hasRun && state == "completed" && !run.CreatedAt.IsZero() && !run.UpdatedAt.IsZero() {
			latency := run.UpdatedAt.Sub(run.CreatedAt).Seconds()
			if latency >= 0 {
				t.latencies = append(t.latencies, latency)
			}
			addCost(t, run.CostUSD)
		}
	}
	for i := range report.Workers {
		for j := range report.Workers[i].Tasks {
			t := &report.Workers[i].Tasks[j]
			t.MedianLatencySeconds = medianLatency(t.latencies)
			t.latencies = nil
			t.Confidence = taskConfidence(t.Samples, t.MissingCost, t.Inconclusive)
			if t.ObservedCostUSD == nil && t.CostSamples == 0 && t.Completed > 0 {
				report.Notes = append(report.Notes, "no observed cost for "+report.Workers[i].Worker+" "+t.Task+" runs; spend is never inferred")
			}
		}
	}
	if otherRuns > 0 {
		report.Notes = append(report.Notes, fmt.Sprintf("%d completed runs had no evidence-backed task type and were excluded", otherRuns))
	}
	report.Notes = sortedUniqueNotes(report.Notes)
	// Advisory rank: only workers passing every mandatory gate, in a
	// deterministic, explainable order.
	ranked := make([]*WorkerPerformance, 0, len(report.Workers))
	for i := range report.Workers {
		w := &report.Workers[i]
		total := 0
		for _, t := range w.Tasks {
			total += t.Samples
		}
		if w.Eligible && total > 0 {
			ranked = append(ranked, w)
		}
	}
	slices.SortFunc(ranked, func(a, b *WorkerPerformance) int {
		if c := scoreOf(a) - scoreOf(b); c != 0 {
			return -c
		}
		return strings.Compare(a.Worker, b.Worker)
	})
	for rank, w := range ranked {
		w.Rank = rank + 1
		var reasons []string
		for _, t := range w.Tasks {
			switch t.Task {
			case "review":
				reason := fmt.Sprintf("%d validated review report(s)", t.ValidatedReports)
				if t.MergedPRs > 0 {
					reason += fmt.Sprintf(", %d merged PR(s)", t.MergedPRs)
				}
				reasons = append(reasons, reason)
			case "remediation":
				reason := fmt.Sprintf("%d accepted fix(es), %d regression(s), %d inconclusive", t.AcceptedFixes, t.Regressions, t.Inconclusive)
				if t.MergedPRs > 0 {
					reason += fmt.Sprintf(", %d merged PR(s)", t.MergedPRs)
				}
				reasons = append(reasons, reason)
			}
		}
		w.RankReason = "advisory: " + strings.Join(reasons, "; ")
	}
	return report
}

func scoreOf(w *WorkerPerformance) int {
	score := 0
	for _, t := range w.Tasks {
		score += 10*t.AcceptedFixes + 5*t.MergedPRs + 3*t.ValidatedReports - 5*t.Regressions - t.Inconclusive
	}
	return score
}

func latestReviewForMerge(reviews []performanceReview, m performanceMerge) (performanceReview, bool) {
	var best performanceReview
	found := false
	for _, r := range reviews {
		if !strings.EqualFold(r.Repo, m.Repo) || r.PR != m.PR || r.Head != m.Head || r.Reviewer == "" {
			continue
		}
		if !found || r.Admitted.After(best.Admitted) {
			best, found = r, true
		}
	}
	return best, found
}

func latestVerifyForMerge(verifies []performanceVerify, m performanceMerge) (performanceVerify, bool) {
	var best performanceVerify
	found := false
	for _, v := range verifies {
		if !strings.EqualFold(v.Repo, m.Repo) || v.PR != m.PR || v.Head != m.Head || v.Fixer == "" {
			continue
		}
		if !found || v.At.After(best.At) {
			best, found = v, true
		}
	}
	return best, found
}

func sortedUniqueNotes(notes []string) []string {
	slices.Sort(notes)
	return slices.Compact(notes)
}

// PerformanceLoadOptions names the local sources for performance scoring. The
// worker inventory is required for eligibility gating; a missing runs store is
// reported as a note, never as zeroes.
type PerformanceLoadOptions struct {
	RunsDBPath  string
	WorkersPath string
}

// LoadWorkerPerformance reads ledger evidence, the run store and the worker
// inventory and computes the advisory report at a fixed clock. It performs no
// writes, provider calls or dispatch.
func LoadWorkerPerformance(ctx context.Context, now time.Time, window time.Duration, ledger *Ledger, opts PerformanceLoadOptions) (PerformanceReport, error) {
	f, err := os.Open(opts.WorkersPath)
	if err != nil {
		return PerformanceReport{}, fmt.Errorf("worker inventory: %w", err)
	}
	defer f.Close()
	in, err := readDispatchInput(f)
	if err != nil {
		return PerformanceReport{}, err
	}
	claims, err := ledger.DispatchClaims(ctx)
	if err != nil {
		return PerformanceReport{}, err
	}
	reviews, err := ledger.PerformanceReviews(ctx)
	if err != nil {
		return PerformanceReport{}, err
	}
	verifies, err := ledger.PerformanceVerifies(ctx)
	if err != nil {
		return PerformanceReport{}, err
	}
	rechecks, err := ledger.PerformanceRechecks(ctx)
	if err != nil {
		return PerformanceReport{}, err
	}
	merges, err := ledger.PerformanceMerges(ctx)
	if err != nil {
		return PerformanceReport{}, err
	}
	_, _, runs, err := loadOperationsRuns(ctx, opts.RunsDBPath, now.Add(-window), now)
	if err != nil {
		return PerformanceReport{}, err
	}
	return BuildWorkerPerformance(now, window, PerformanceInput{
		Workers:  SummarizeWorkers(in.Workers, now),
		Claims:   claims,
		Runs:     runs,
		Reviews:  reviews,
		Verifies: verifies,
		Rechecks: rechecks,
		Merges:   merges,
	}), nil
}
