package vcto

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

// ConductorOptions configures one headless factory pass. Observe-only is the
// default: with Apply false the pass reads and caches but never writes, so a
// cold start matches the VCTO rollout's read-parity stage.
type ConductorOptions struct {
	Repo            string
	Teams           []string
	LedgerPath      string
	Profile         string // Linear MCP only
	QuotaProfile    string // Empty uses the active Hermes profile.
	Checkout        string
	WorkersPath     string
	Apply           bool
	MergeAuthorized bool
	MinWorkers      int
	MaxPRs          int
	TrustedBots     []string
	Channel         string
	Reviewer        string
	// Triage, when set, adds the Linear triage sweep stage. Its Apply flag
	// is forced to the pass-level Apply; a sweep never writes in an
	// observe-only pass.
	Triage *TriageSweepOptions
	// ReviewDispatch, when set, adds the quota-aware review dispatch stage.
	ReviewDispatch      bool
	ReviewProviderOrder []string
}

// ConductorReport is the per-pass rollup the conductor logs. Counts come from
// the same Reconcile the CLI sync emits, so the TUI pane and the conductor
// agree on one observation.
type ConductorReport struct {
	SchemaVersion int       `json:"schema_version"`
	ObservedAt    time.Time `json:"observed_at"`
	Repo          string    `json:"repo"`
	OpenPRs       int       `json:"open_prs"`
	InReview      int       `json:"in_review"`
	InProgress    int       `json:"in_progress"`
	ActiveWorkers int       `json:"active_workers"`
	HeldClaims    int       `json:"held_claims"`
	// Distinguish an empty sweep from a pass with no sweep configured.
	TriageEnabled bool     `json:"triage_enabled"`
	TriageFound   int      `json:"triage_found"`
	TriageApplied int      `json:"triage_applied"`
	Applied       bool     `json:"applied"`
	Actions       []string `json:"actions,omitempty"`
	ReviewEnabled      bool   `json:"review_enabled,omitempty"`
	ReviewProvider     string `json:"review_provider,omitempty"`
	ReviewQuotaRemaining *int `json:"review_quota,omitempty"`
}

// ConductorPass runs one factory cycle against the shared ledger. It is pure
// over the injected readers so tests never touch the network. The chain order
// is fixed: observe, occupancy, then (in apply mode) the review scheduler,
// then the triage sweep (preview unless the pass applies).
func ConductorPass(ctx context.Context, opts ConductorOptions, now time.Time,
	github func(context.Context, string) ([]ObservedPR, error),
	linear func(context.Context, string) ([]ObservedIssue, error),
	probe func(context.Context, string) ([]ExternalSession, error),
	schedule func(context.Context, ScheduleOptions) (ScheduleReport, error),
	sweep func(context.Context, TriageSweepOptions) (TriageSweepPlan, error),
) (ConductorReport, error) {
	if len(opts.Teams) == 0 {
		return ConductorReport{}, fmt.Errorf("conductor: at least one Linear team is required")
	}
	if opts.Repo == "" {
		return ConductorReport{}, fmt.Errorf("conductor: an active repository is required")
	}
	scope, err := Enroll([]string{opts.Repo}, opts.Teams)
	if err != nil {
		return ConductorReport{}, fmt.Errorf("conductor: %w", err)
	}
	ledger, err := OpenLedger(ctx, opts.LedgerPath)
	if err != nil {
		return ConductorReport{}, err
	}
	defer ledger.Close()

	report := ConductorReport{SchemaVersion: 1, ObservedAt: now.UTC(), Repo: opts.Repo, Applied: opts.Apply}

	// 1. Observe: one complete reconcile, committed only on full success.
	view, err := Reconcile(ctx, ledger, scope, now, github, linear)
	if err != nil {
		return report, fmt.Errorf("conductor observe: %w", err)
	}
	if _, err := ledger.AppendSnapshotFact(ctx, scope, view.Fact(), view.Workers); err != nil {
		return report, fmt.Errorf("conductor history: %w", err)
	}
	report.OpenPRs = len(view.OpenPRs)
	report.InReview = len(view.InReview)
	report.InProgress = len(view.InProgress)
	report.Actions = append(report.Actions, fmt.Sprintf("observe: %d prs, %d review, %d progress", report.OpenPRs, report.InReview, report.InProgress))

	// 2. Occupancy: count scoped live sessions as busy workers.
	if probe != nil && opts.Checkout != "" {
		if sessions, pErr := probe(ctx, opts.Checkout); pErr == nil {
			for _, s := range sessions {
				if s.Scoped {
					report.ActiveWorkers++
				}
			}
		}
	}
	if claims, cErr := ledger.DispatchClaims(ctx); cErr == nil {
		for _, c := range claims {
			if c.Held {
				report.HeldClaims++
			}
		}
	}
	report.ActiveWorkers += report.HeldClaims

	// 3. Apply stage: run the review scheduler when authorized.
	if opts.Apply && schedule != nil {
		sched, sErr := schedule(ctx, ScheduleOptions{
			Repo:            opts.Repo,
			TrustedBots:     opts.TrustedBots,
			Channel:         opts.Channel,
			Reviewer:        opts.Reviewer,
			LedgerPath:      opts.LedgerPath,
			MaxPRs:          opts.MaxPRs,
			Apply:           true,
			MergeAuthorized: opts.MergeAuthorized,
		})
		if sErr != nil {
			return report, fmt.Errorf("conductor schedule: %w", sErr)
		}
		for _, pr := range sched.PRs {
			report.Actions = append(report.Actions, fmt.Sprintf("pr#%d %s", pr.Number, pr.Action))
		}
	}

	// 4. Triage sweep: discover, route, enrich, and — like every Linear
	// write in this pass — only under Apply.
	if opts.Triage != nil && sweep != nil {
		report.TriageEnabled = true
		sweepOpts := *opts.Triage
		sweepOpts.Apply = opts.Apply
		sweepOpts.LedgerPath = opts.LedgerPath
		plan, tErr := sweep(ctx, sweepOpts)
		if tErr != nil {
			return report, fmt.Errorf("conductor triage sweep: %w", tErr)
		}
		applied := 0
		for _, issue := range plan.Issues {
			if len(issue.Blockers) == 0 {
				applied++
			} else {
				report.Actions = append(report.Actions, fmt.Sprintf("triage %s: %s", issue.Issue, strings.Join(issue.Blockers, "; ")))
			}
		}
		if opts.Apply {
			report.TriageApplied = applied
		}
		report.TriageFound = len(plan.Issues)
		report.Actions = append(report.Actions, fmt.Sprintf("triage sweep: %d candidates", len(plan.Issues)))
	}

	// 5. Review dispatch: quota-aware provider selection on the 30m cadence.
	if opts.ReviewDispatch {
		report.ReviewEnabled = true
		quota, qErr := reviewQuotaReader(ctx, opts.QuotaProfile)
		if qErr != nil {
			// Never block on quota read failure; fallback to spark.
			report.ReviewProvider = "spark"
			report.Actions = append(report.Actions, fmt.Sprintf("review dispatch via spark (quota read failed: %v)", qErr))
		} else {
			provider, remaining := SelectReviewProviderFromQuota(quota, opts.ReviewProviderOrder, now)
			report.ReviewProvider = provider
			if remaining >= 0 {
				v := remaining
				report.ReviewQuotaRemaining = &v
			}
			if provider != "" {
				if remaining >= 0 {
					report.Actions = append(report.Actions, fmt.Sprintf("review dispatch via %s (%d%%)", provider, remaining))
				} else {
					report.Actions = append(report.Actions, fmt.Sprintf("review dispatch via %s", provider))
				}
			}
		}
	}
	return report, nil
}

// reviewQuotaReader is the quota source for the review stage; overridden in tests.
var reviewQuotaReader = ReadHermesDispatchQuota


// RunConductor drives ConductorPass on an interval until ctx is cancelled.
// A zero interval runs exactly one pass. In the loop, a failed pass is
// logged and the next tick retries, so a transient gh/Ollama hiccup does
// not kill the factory; under --once the first failure is returned.
func RunConductor(ctx context.Context, opts ConductorOptions, interval time.Duration, log io.Writer,
	github func(context.Context, string) ([]ObservedPR, error),
	linear func(context.Context, string) ([]ObservedIssue, error),
	probe func(context.Context, string) ([]ExternalSession, error),
	schedule func(context.Context, ScheduleOptions) (ScheduleReport, error),
	sweep func(context.Context, TriageSweepOptions) (TriageSweepPlan, error),
) error {
	for {
		report, err := ConductorPass(ctx, opts, time.Now(), github, linear, probe, schedule, sweep)
		if err != nil {
			if log != nil {
				fmt.Fprintf(log, "conductor pass failed: %v\n", err)
			}
			if interval <= 0 {
				return err
			}
		} else if log != nil {
			line := fmt.Sprintf("conductor %s repo=%s prs=%d review=%d progress=%d workers=%d",
				report.ObservedAt.Format(time.RFC3339), report.Repo, report.OpenPRs, report.InReview, report.InProgress, report.ActiveWorkers)
			if opts.Triage != nil {
				line += fmt.Sprintf(" triage=%d", report.TriageFound)
			}
			if opts.ReviewDispatch {
				line += fmt.Sprintf(" review_provider=%s", report.ReviewProvider)
			}
			fmt.Fprintf(log, "%s\n", line)
		}
		if interval <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}
