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

func vctoAssignCmd() *cobra.Command {
	var opts vcto.AssignOptions
	var expected string
	var decider bool
	var repositories string
	cmd := &cobra.Command{
		Use:   "assign ISSUE",
		Short: "Preview or launch a dispatched build for one triaged Linear issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 35*time.Minute)
			defer cancel()
			opts.Issue = args[0]
			cfgPath, err := cmd.Flags().GetString("config")
			if err != nil {
				return err
			}
			cfg, err := config.Load(config.Flags{Config: cfgPath})
			if err != nil {
				return err
			}
			if opts.Apply {
				at, parseErr := time.Parse(time.RFC3339Nano, expected)
				if parseErr != nil || at.IsZero() {
					return fmt.Errorf("--apply requires --expected-updated-at from the preview")
				}
				if decider {
					return fmt.Errorf("--decider consults the advisory decision model on the preview only; drop it for --apply")
				}
				opts.ExpectedUpdatedAt = at
			} else if cmd.Flags().Changed("expected-updated-at") {
				return fmt.Errorf("--expected-updated-at requires --apply")
			} else if decider {
				cfgPath, err := cmd.Flags().GetString("config")
				if err != nil {
					return err
				}
				advisor, err := buildDeciderAdvisor(cfgPath, repositories)
				if err != nil {
					return err
				}
				opts.Advisor = advisor
			}
			result, err := vcto.AssignIssue(ctx, cfg.Config, opts, cmd.ErrOrStderr())
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			if encErr := enc.Encode(result); encErr != nil && err == nil {
				return encErr
			}
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Profile, "profile", "default", "Linear MCP OAuth profile")
	f.StringVar(&opts.Team, "linear-team", "", "expected Linear team UUID (required)")
	f.StringVar(&opts.Owner, "owner", "", "expected Linear assignee UUID (required)")
	f.StringVar(&opts.Repo, "repo", "", "explicitly mapped GitHub owner/repo (required)")
	f.StringVar(&opts.WorkersFixture, "workers", "", "operator-approved worker inventory JSON (required for --apply)")
	f.StringVar(&opts.QuotaProfile, "quota-profile", "", "Hermes profile for cached quota")
	f.StringVar(&opts.LedgerPath, "db", vcto.DefaultLedgerPath, "shared VCTO reservation ledger")
	f.StringVar(&opts.CheckoutRoot, "checkout", "", "local Git checkout root matching the enrolled repository (required for --apply)")
	f.StringVar(&opts.Job, "job", "", "stable job identifier for dispatch deduplication (required)")
	f.StringVar(&opts.Worker, "worker", "", "explicitly approved worker ID (required)")
	f.StringVar(&opts.Model, "model", "", "exact model for the selected worker (required)")
	f.BoolVar(&opts.Apply, "apply", false, "launch the dispatched build instead of previewing")
	f.BoolVar(&opts.CursorAddOnOK, "cursor-add-on-ok", false, "confirm the chosen Cursor model bills to Cursor's untracked $20 add-on usage cap (claude-* and any non composer-*/gpt-* model)")
	f.BoolVar(&decider, "decider", false, "consult the configured advisory decision model for suggestions (preview only)")
	f.StringVar(&repositories, "repositories", "", "candidate OWNER/REPO set for the decider's repository suggestion, comma-separated (urgency-only without it)")
	f.StringVar(&expected, "expected-updated-at", "", "require this issue revision from the preview before launching")
	for _, name := range []string{"linear-team", "owner", "repo", "job", "worker", "model"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
