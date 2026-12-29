package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// newTriageEnricher builds the sweep enricher from config, resolving
// api_key_env to the named environment variable's value. A named but
// unset or empty variable is a loud configuration error, never a silent
// keyless attempt against an authenticated endpoint.
func newTriageEnricher(cfg config.VCTOTriageEnricher) (*vcto.Enricher, error) {
	apiKey := ""
	if cfg.APIKeyEnv != "" {
		apiKey = os.Getenv(cfg.APIKeyEnv)
		if apiKey == "" {
			return nil, fmt.Errorf("vcto.triage.enricher.api_key_env %s is not set", cfg.APIKeyEnv)
		}
	}
	return vcto.NewEnricher(cfg.URL, cfg.Model, cfg.MaxTokens, apiKey)
}

func vctoTriageCmd(preview func(context.Context, string, string, string, string, string, io.Writer, *vcto.TriageAdvisor) (vcto.TriagePlan, error)) *cobra.Command {
	var profile, team, repo, owner, db, expected string
	var apply, decider bool
	var repositories string
	cmd := &cobra.Command{Use: "triage ISSUE", Short: "Preview or explicitly apply triage for one Linear issue", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if cmd.Flags().Changed("repositories") && !decider {
			return fmt.Errorf("--repositories participates only with --decider")
		}
		if decider && apply {
			return fmt.Errorf("--decider consults the advisory decision model on the preview only; drop it for --apply")
		}
		var advisor *vcto.TriageAdvisor
		if decider {
			cfgPath, err := cmd.Flags().GetString("config")
			if err != nil {
				return err
			}
			advisor, err = buildDeciderAdvisor(cfgPath, repositories)
			if err != nil {
				return err
			}
		}
		var plan vcto.TriagePlan
		var err error
		if apply {
			at, parseErr := time.Parse(time.RFC3339Nano, expected)
			if parseErr != nil || at.IsZero() {
				return fmt.Errorf("--apply requires --expected-updated-at from the preview")
			}
			ledger, openErr := vcto.OpenLedger(ctx, db)
			if openErr != nil {
				return openErr
			}
			defer ledger.Close()
			plan, err = vcto.ApplyTriage(ctx, ledger, profile, args[0], team, repo, owner, at, cmd.ErrOrStderr())
		} else {
			if cmd.Flags().Changed("expected-updated-at") {
				return fmt.Errorf("--expected-updated-at requires --apply")
			}
			plan, err = preview(ctx, profile, args[0], team, repo, owner, cmd.ErrOrStderr(), advisor)
		}
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if apply {
			return enc.Encode(struct {
				vcto.TriagePlan
				Applied bool `json:"applied"`
			}{plan, true})
		}
		return enc.Encode(plan)
	}}
	cmd.Flags().StringVar(&profile, "profile", "default", "Linear MCP OAuth profile")
	cmd.Flags().StringVar(&team, "linear-team", "", "expected Linear team UUID")
	cmd.Flags().StringVar(&repo, "repo", "", "explicitly mapped GitHub owner/repo")
	cmd.Flags().StringVar(&owner, "owner", "", "proposed Linear assignee UUID")
	cmd.Flags().BoolVar(&apply, "apply", false, "update Linear instead of previewing")
	cmd.Flags().StringVar(&expected, "expected-updated-at", "", "require this issue revision from the preview before updating")
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared SQLite ledger for deduplicating triage updates")
	cmd.Flags().BoolVar(&decider, "decider", false, "consult the configured advisory decision model for suggestions (preview only)")
	cmd.Flags().StringVar(&repositories, "repositories", "", "candidate OWNER/REPO set for the decider's repository suggestion, comma-separated (urgency-only without it)")
	for _, flag := range []string{"linear-team", "repo", "owner"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	cmd.AddCommand(vctoTriageSweepCmd())
	return cmd
}

// vctoTriageSweepCmd sweeps every enrolled team's Triage column: it lists
// the active Triage issues, routes and enriches them from config, and — with
// --apply — performs the guarded write for every unblocked candidate.
// Observe-only JSON is the default output.
func vctoTriageSweepCmd() *cobra.Command {
	var profile, db string
	var apply bool
	var teams []string
	cmd := &cobra.Command{
		Use:   "sweep",
		Short: "Preview or apply triage routing for every active Triage issue",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			defer cancel()
			cfg, err := config.Load(config.Flags{Config: configPath(cmd)})
			if err != nil {
				return err
			}
			if len(teams) == 0 {
				teams = cfg.Config.VCTO.LinearTeams
			}
			if len(teams) == 0 {
				return fmt.Errorf("sweep requires at least one --linear-team (or vcto.linear_teams in config)")
			}
			if cfg.Config.VCTO.Triage == nil {
				return fmt.Errorf("sweep requires a vcto.triage config section (owner, routes)")
			}
			triageCfg := *cfg.Config.VCTO.Triage
			if err := vcto.ValidateTriageConfig(triageCfg); err != nil {
				return err
			}
			opts := vcto.TriageSweepOptions{
				Profile:    profile,
				Teams:      teams,
				Routes:     triageCfg.Routes,
				Apply:      apply,
				LedgerPath: db,
			}
			if triageCfg.Enricher != nil {
				enricher, err := newTriageEnricher(*triageCfg.Enricher)
				if err != nil {
					return err
				}
				opts.Enricher = enricher
			}
			plan, err := vcto.SweepTriage(ctx, opts, triageCfg, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(plan)
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "default", "Linear MCP OAuth profile")
	cmd.Flags().StringSliceVar(&teams, "linear-team", nil, "enrolled Linear team UUID (repeatable; default: config)")
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared SQLite ledger for deduplicating triage updates")
	cmd.Flags().BoolVar(&apply, "apply", false, "update Linear instead of previewing")
	return cmd
}
