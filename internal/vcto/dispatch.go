package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/arbiter"
	"github.com/Vala-Claims/temper/internal/config"
)

// DispatchRequest describes the policy and identity requirements for one job.
type DispatchRequest struct {
	Repo    string `json:"repo"`
	Role    string `json:"role"`
	Builder string `json:"builder,omitempty"`
}

// WorkerStatus is an operator-supplied snapshot of a worker and its quota windows.
type WorkerStatus struct {
	ID                string        `json:"id"`
	Identity          string        `json:"identity"`
	Agent             string        `json:"agent"`
	Provider          string        `json:"provider"`
	Repos             []string      `json:"repos"`
	Roles             []string      `json:"roles"`
	Health            string        `json:"health"`
	HealthReason      string        `json:"health_reason,omitempty"`
	ObservedAt        time.Time     `json:"observed_at"`
	ValidForSeconds   int           `json:"valid_for_seconds"`
	Capacity          int           `json:"capacity"`
	Active            int           `json:"active"`
	PauseUntil        time.Time     `json:"pause_until,omitempty"`
	Quotas            []QuotaWindow `json:"quotas"`
	HermesQuotaKey    string        `json:"hermes_quota_key,omitempty"`
	SSHHost           string        `json:"ssh_host,omitempty"`
	SSHUser           string        `json:"ssh_user,omitempty"`
	RemoteDir         string        `json:"remote_dir,omitempty"`
	SSHIdentityFile   string        `json:"ssh_identity_file,omitempty"`
	SSHKnownHostsFile string        `json:"ssh_known_hosts_file,omitempty"`
	Runner            Runner        `json:"-"`
	RunnerCapture     RunnerCapture `json:"-"`
	quotaReason       string
}

// QuotaWindow describes a provider allowance as observed, never inferred.
type QuotaWindow struct {
	RemainingPercent *int      `json:"remaining_percent"`
	ResetsAt         time.Time `json:"resets_at"`
}

// DispatchDecision explains the selection or why the job remains queued.
type DispatchDecision struct {
	State    string                   `json:"state"`
	Selected *DispatchRoute           `json:"selected,omitempty"`
	Checks   []DispatchCheck          `json:"checks"`
	Decider  *DispatchDeciderAdvisory `json:"decider,omitempty"`
}

// DispatchRoute identifies the proposed worker and existing runtime adapter.
type DispatchRoute struct {
	Worker   string `json:"worker"`
	Agent    string `json:"agent"`
	Provider string `json:"provider"`
}

// DispatchCheck records each worker's eligibility.
type DispatchCheck struct {
	Worker string `json:"worker"`
	Reason string `json:"reason"`
}

// ReadDispatchPreview projects a fixture through production routing rules without starting a worker.
func ReadDispatchPreview(r io.Reader, cfg config.Config, now time.Time) (DispatchDecision, error) {
	return readDispatchPreview(r, cfg, now, nil, nil, nil, nil)
}

// ReadDispatchPreviewWithQuota replaces fixture quota windows with a Hermes snapshot.
func ReadDispatchPreviewWithQuota(r io.Reader, cfg config.Config, now time.Time, quota DispatchQuota) (DispatchDecision, error) {
	return readDispatchPreview(r, cfg, now, &quota, nil, nil, nil)
}

// ReadDispatchPreviewWithAdvisor attaches the advisory harness suggestion for
// the post-gate pool onto the preview decision. Read-only, display-only: any
// advisory failure renders the block absent and never changes the decision.
func ReadDispatchPreviewWithAdvisor(r io.Reader, cfg config.Config, now time.Time, advisor *DispatchAdvisor) (DispatchDecision, error) {
	return readDispatchPreview(r, cfg, now, nil, advisor, nil, nil)
}

// ReadDispatchPreviewWithQuotaAndAdvisor combines the Hermes quota snapshot
// with the advisory harness suggestion.
func ReadDispatchPreviewWithQuotaAndAdvisor(r io.Reader, cfg config.Config, now time.Time, quota DispatchQuota, advisor *DispatchAdvisor) (DispatchDecision, error) {
	return readDispatchPreview(r, cfg, now, &quota, advisor, nil, nil)
}

// OccupancyOpts enables live IDE session probing before worker selection.
type OccupancyOpts struct {
	Checkout string
}

// ReadDispatchPreviewFull is the one call for every preview input: quota,
// advisory, and active pauses. Paused workers render ineligible in the
// checks with the pause's own words; nothing else changes.
func ReadDispatchPreviewFull(r io.Reader, cfg config.Config, now time.Time, quota *DispatchQuota, advisor *DispatchAdvisor, pauses []Pause) (DispatchDecision, error) {
	return readDispatchPreview(r, cfg, now, quota, advisor, pauses, nil)
}

// ReadDispatchPreviewFullWithOccupancy is ReadDispatchPreviewFull with optional
// live session occupancy merged into worker active counts.
func ReadDispatchPreviewFullWithOccupancy(r io.Reader, cfg config.Config, now time.Time, quota *DispatchQuota, advisor *DispatchAdvisor, pauses []Pause, occ *OccupancyOpts) (DispatchDecision, error) {
	return readDispatchPreview(r, cfg, now, quota, advisor, pauses, occ)
}

func readDispatchPreview(r io.Reader, cfg config.Config, now time.Time, quota *DispatchQuota, advisor *DispatchAdvisor, pauses []Pause, occ *OccupancyOpts) (DispatchDecision, error) {
	input, err := readDispatchInput(r)
	if err != nil {
		return DispatchDecision{}, err
	}
	if quota != nil {
		for i := range input.Workers {
			quota.apply(&input.Workers[i], now)
		}
	}
	workers := input.Workers
	if occ != nil && strings.TrimSpace(occ.Checkout) != "" {
		sessions, probeErr := ProbeExternalSessions(context.Background(), occ.Checkout)
		if probeErr != nil {
			return DispatchDecision{}, fmt.Errorf("probe external sessions: %w", probeErr)
		}
		workers = ApplyOccupancy(workers, input.Request.Repo, occ.Checkout, sessions)
		remote, probeErr := RemoteOccupancy(context.Background(), workers)
		if probeErr != nil {
			return DispatchDecision{}, probeErr
		}
		workers = remote
	}
	decision, err := SelectWorkerGated(cfg, input.Request, workers, now, pauses)
	if err != nil {
		return DispatchDecision{}, err
	}
	if advisor != nil {
		// Advisory only: the option set is drawn from the post-gate pool
		// (the same eligibility the selection used), a decider failure
		// renders the block absent, and the decision itself is unchanged.
		eligible := make([]string, 0, len(decision.Checks))
		for _, c := range decision.Checks {
			if c.Reason == "eligible" {
				eligible = append(eligible, c.Worker)
			}
		}
		if adv, advErr := dispatchAskAdvisory(context.Background(), advisor, input.Workers, eligible); advErr == nil && adv != nil {
			decision.Decider = adv
		}
	}
	return decision, nil
}

type dispatchInput struct {
	Request DispatchRequest `json:"request"`
	Workers []WorkerStatus  `json:"workers"`
}

func readDispatchInput(r io.Reader) (dispatchInput, error) {
	var input dispatchInput
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil {
		return dispatchInput{}, fmt.Errorf("decode dispatch fixture: %w", err)
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		return dispatchInput{}, fmt.Errorf("expected one JSON fixture")
	}
	if input.Workers == nil {
		return dispatchInput{}, fmt.Errorf("workers array is required")
	}
	return input, nil
}

// SelectWorker evaluates explicitly enrolled workers; it never falls back outside policy.
// Pauses are consulted only through SelectWorkerGated where the caller has loaded them.
func SelectWorker(cfg config.Config, req DispatchRequest, workers []WorkerStatus, now time.Time) (DispatchDecision, error) {
	return SelectWorkerGated(cfg, req, workers, now, nil)
}

// SelectWorkerGated is SelectWorker with active pauses consulted exactly like
// quota: a paused worker, repository, or factory makes the pool ineligible
// with a refusal naming the pause verbatim. It never silently deprioritizes.
func SelectWorkerGated(cfg config.Config, req DispatchRequest, workers []WorkerStatus, now time.Time, pauses []Pause) (DispatchDecision, error) {
	if _, err := Enroll([]string{req.Repo}, []string{"dispatch"}); err != nil {
		return DispatchDecision{}, err
	}
	switch req.Role {
	case "build":
	case "review", "acceptance":
		if strings.TrimSpace(req.Builder) == "" {
			return DispatchDecision{}, fmt.Errorf("role %q requires the builder identity so the reviewer or acceptance runner is independent", req.Role)
		}
	default:
		return DispatchDecision{}, fmt.Errorf("use role build, review, or acceptance")
	}
	out := DispatchDecision{State: "queued", Checks: []DispatchCheck{}}
	sorted := slices.Clone(workers)
	slices.SortFunc(sorted, func(a, b WorkerStatus) int { return strings.Compare(a.ID, b.ID) })
	var best *WorkerStatus
	var bestQuota int
	for i := range sorted {
		w := &sorted[i]
		if !teamPattern.MatchString(w.ID) || i > 0 && w.ID == sorted[i-1].ID {
			return DispatchDecision{}, fmt.Errorf("invalid or duplicate worker ID %q", w.ID)
		}
		quota, reason := workerEligibility(cfg, req, *w, now, pauses)
		out.Checks = append(out.Checks, DispatchCheck{Worker: w.ID, Reason: reason})
		if reason != "eligible" {
			continue
		}
		if best == nil || betterWorker(*w, quota, *best, bestQuota) {
			best = w
			bestQuota = quota
		}
	}
	if best != nil {
		out.State = "selected"
		out.Selected = &DispatchRoute{Worker: best.ID, Agent: best.Agent, Provider: best.Provider}
	}
	return out, nil
}

func workerEligibility(cfg config.Config, req DispatchRequest, w WorkerStatus, now time.Time, pauses []Pause) (int, string) {
	if reason, blocked := PauseBlocksDispatch(pauses, req.Repo, w.ID, now); blocked {
		return 0, reason
	}
	if strings.TrimSpace(w.Identity) == "" {
		return 0, "missing worker identity"
	}
	if (req.Role == "review" || req.Role == "acceptance") && strings.EqualFold(strings.TrimSpace(req.Builder), strings.TrimSpace(w.Identity)) {
		return 0, "builder cannot " + req.Role + " their own work"
	}
	if !slices.Contains(w.Roles, req.Role) || !slices.ContainsFunc(w.Repos, func(repo string) bool { return strings.EqualFold(repo, req.Repo) }) {
		return 0, "not enrolled for repository and role"
	}
	if !agent.ImplementedCfg(w.Agent, cfg) || w.Agent != agent.Normalize(w.Agent) || w.Provider == "" {
		return 0, "missing or unsupported adapter/provider"
	}
	if ok, why := arbiter.RouteAllowed(cfg, w.Agent, w.Provider); !ok {
		return 0, why
	}
	// Also check aliases against their canonical adapter so a deny cannot be evaded by an alias.
	if canonical := agent.TypeOf(w.Agent); canonical != "" && canonical != "temper" && canonical != w.Agent {
		if ok, why := arbiter.RouteAllowed(cfg, canonical, w.Provider); !ok {
			return 0, why
		}
	}
	if w.Health != "ready" {
		return 0, "worker is not healthy"
	}
	if w.PauseUntil.After(now) {
		return 0, "worker is paused until " + w.PauseUntil.UTC().Format(time.RFC3339)
	}
	if w.ValidForSeconds <= 0 || w.ValidForSeconds > 86400 || w.ObservedAt.IsZero() || w.ObservedAt.After(now) || !now.Before(w.ObservedAt.Add(time.Duration(w.ValidForSeconds)*time.Second)) {
		return 0, "worker observation is missing or stale"
	}
	if w.Capacity < 1 || w.Capacity > 1_000_000 || w.Active < 0 || w.Active >= w.Capacity {
		return 0, "no worker capacity"
	}
	if w.quotaReason != "" {
		return 0, w.quotaReason
	}
	if len(w.Quotas) == 0 {
		return 0, "quota is unknown"
	}
	headroom := 100
	for _, q := range w.Quotas {
		if q.RemainingPercent == nil || *q.RemainingPercent < 0 || *q.RemainingPercent > 100 || !q.ResetsAt.After(now) {
			return 0, "quota is unknown or needs refresh"
		}
		if *q.RemainingPercent == 0 {
			return 0, "quota exhausted until " + q.ResetsAt.UTC().Format(time.RFC3339)
		}
		headroom = min(headroom, *q.RemainingPercent)
	}
	return headroom, "eligible"
}

func betterWorker(a WorkerStatus, aq int, b WorkerStatus, bq int) bool {
	// Prefer lower proportional load, then more quota headroom. Input is sorted by ID for ties.
	left, right := int64(a.Active)*int64(b.Capacity), int64(b.Active)*int64(a.Capacity)
	if left != right {
		return left < right
	}
	return aq > bq
}
