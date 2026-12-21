package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// configPath reads the shared --config flag when the command defines it.
func configPath(cmd *cobra.Command) string {
	if cmd.Flags().Lookup("config") != nil {
		path, _ := cmd.Flags().GetString("config")
		return path
	}
	return ""
}

// vctoConductorCmd is the headless factory loop for an always-on host. It
// drives the same read model as `sync` and, with --apply, the review
// scheduler. Observe-only is the default so a cold start matches the rollout
// plan's read-parity stage.
func vctoConductorCmd() *cobra.Command {
	var opts vcto.ConductorOptions
	var once, jsonOutput bool
	var interval time.Duration
	var triage bool
	var review bool
	cmd := &cobra.Command{
		Use:   "conductor",
		Short: "Run the software-factory loop against the shared ledger",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if jsonOutput && !once {
				return fmt.Errorf("--json requires --once")
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			cfg, err := config.Load(config.Flags{Config: configPath(cmd)})
			if err != nil {
				return err
			}
			if opts.Repo == "" {
				resolved, err := resolveSingleVCTORepo(cmd, "")
				if err != nil {
					return err
				}
				opts.Repo = resolved.Repo
			}
			if len(opts.Teams) == 0 {
				opts.Teams = cfg.Config.VCTO.LinearTeams
			}
			if len(opts.Teams) == 0 {
				return fmt.Errorf("conductor requires at least one --linear-team (or vcto.linear_teams in config)")
			}
			var triageCfg config.VCTOTriage
			var runner func(context.Context, vcto.TriageSweepOptions) (vcto.TriageSweepPlan, error)
			if triage {
				if cfg.Config.VCTO.Triage == nil {
					return fmt.Errorf("--triage requires a vcto.triage config section")
				}
				triageCfg = *cfg.Config.VCTO.Triage
				if err := vcto.ValidateTriageConfig(triageCfg); err != nil {
					return err
				}
				sweepOpts := vcto.TriageSweepOptions{
					Profile:    opts.Profile,
					Teams:      opts.Teams,
					Routes:     triageCfg.Routes,
					LedgerPath: opts.LedgerPath,
				}
				if triageCfg.Enricher != nil {
					enricher, err := vcto.NewEnricher(triageCfg.Enricher.URL, triageCfg.Enricher.Model, triageCfg.Enricher.MaxTokens)
					if err != nil {
						return err
					}
					sweepOpts.Enricher = enricher
				}
				opts.Triage = &sweepOpts
				runner = func(ctx context.Context, passOpts vcto.TriageSweepOptions) (vcto.TriageSweepPlan, error) {
					return vcto.SweepTriage(ctx, passOpts, triageCfg, cmd.ErrOrStderr())
				}
			}
			if opts.Apply && (opts.Channel == "" || opts.Reviewer == "") {
				return fmt.Errorf("--apply requires --channel and --reviewer")
			}
			if opts.MergeAuthorized && !opts.Apply {
				return fmt.Errorf("--merge-authorized requires --apply")
			}
			if review {
				opts.ReviewDispatch = true
			}
			if opts.MaxPRs <= 0 {
				opts.MaxPRs = 25
			}
			if opts.MinWorkers <= 0 {
				opts.MinWorkers = 1
			}
			if once {
				interval = 0
			} else if interval <= 0 {
				return fmt.Errorf("--interval must be positive, or pass --once")
			}
			read, closeSession, err := vcto.OpenLinearMCPReader(ctx, opts.Profile, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			defer closeSession()
			if jsonOutput {
				report, err := vcto.ConductorPass(ctx, opts, time.Now(), vcto.ReadGitHub, read,
					vcto.ProbeExternalSessions, vcto.ScheduleReviews, runner)
				if err != nil {
					return err
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(report)
			}
			return vcto.RunConductor(ctx, opts, interval, cmd.OutOrStdout(),
				vcto.ReadGitHub, read,
				vcto.ProbeExternalSessions, vcto.ScheduleReviews, runner)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Repo, "repo", "", "GitHub owner/repo (default: flag > config > git origin > shipped default)")
	f.StringSliceVar(&opts.Teams, "linear-team", nil, "enrolled Linear team UUID (repeatable)")
	f.StringVar(&opts.LedgerPath, "db", vcto.DefaultLedgerPath, "shared VCTO SQLite ledger")
	f.StringVar(&opts.Profile, "profile", "default", "Linear MCP OAuth profile")
	f.StringVar(&opts.QuotaProfile, "quota-profile", "", "Hermes profile for cached review quota (default: active Hermes profile)")
	f.StringVar(&opts.Checkout, "checkout", "", "local Git checkout root for occupancy probing")
	f.StringVar(&opts.WorkersPath, "workers", "", "worker inventory JSON")
	f.StringVar(&opts.Channel, "channel", "", "Slack review channel ID (required with --apply)")
	f.StringVar(&opts.Reviewer, "reviewer", "", "Slack user ID of the independent reviewer (required with --apply)")
	f.StringSliceVar(&opts.TrustedBots, "trusted-bot", nil, "explicit GitHub bot login allowed to qualify (repeatable)")
	f.IntVar(&opts.MaxPRs, "max-prs", 25, "maximum open PRs per pass (1-100)")
	f.IntVar(&opts.MinWorkers, "min-workers", 1, "desired minimum busy workers")
	f.BoolVar(&opts.Apply, "apply", false, "perform review requests and merges instead of observing only")
	f.BoolVar(&opts.MergeAuthorized, "merge-authorized", false, "with --apply, run protected merges for green-gate PRs")
	f.BoolVar(&triage, "triage", false, "include the Linear triage sweep stage (writes only under --apply)")
	f.BoolVar(&review, "review", false, "enable quota-aware review dispatch stage (30m cadence)")
	f.StringSliceVar(&opts.ReviewProviderOrder, "review-provider-order", nil, "preferred review provider order (default ollama-cloud,openai,cursor,claude)")
	f.BoolVar(&jsonOutput, "json", false, "emit a versioned JSON report (requires --once)")
	f.BoolVar(&once, "once", false, "run a single pass and exit")
	f.DurationVar(&interval, "interval", 60*time.Second, "time between passes (Go duration; ignored with --once)")
	return cmd
}
