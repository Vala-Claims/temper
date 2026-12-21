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

func vctoAcceptanceCmd() *cobra.Command {
	var bundle, asOf string
	cmd := &cobra.Command{
		Use: "acceptance", Short: "Check a local acceptance bundle without closing an issue", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			now := time.Now()
			if cmd.Flags().Changed("as-of") {
				var err error
				now, err = time.Parse(time.RFC3339Nano, asOf)
				if err != nil {
					return fmt.Errorf("--as-of: %w", err)
				}
			}
			f, err := os.Open(bundle)
			if err != nil {
				return fmt.Errorf("open acceptance bundle: %w", err)
			}
			defer f.Close()
			report, err := vcto.ReadAcceptancePreview(f, now)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(report)
		},
	}
	cmd.Flags().StringVar(&bundle, "bundle", "", "local evidence JSON bundle (required)")
	cmd.Flags().StringVar(&asOf, "as-of", "", "evaluation time in RFC3339 (defaults to now)")
	_ = cmd.MarkFlagRequired("bundle")
	cmd.AddCommand(vctoAcceptanceCloseCmd(), vctoAcceptanceObserveCmd(), vctoAcceptanceAssembleCmd(), vctoAcceptanceResultsCmd())
	return cmd
}

func vctoAcceptanceCloseCmd() *cobra.Command {
	var opts vcto.ClosureOptions
	var expected string
	cmd := &cobra.Command{
		Use:   "close ISSUE",
		Short: "Preview or apply the Linear Done transition for a verified acceptance bundle",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			opts.Issue = args[0]
			if opts.Apply {
				at, parseErr := time.Parse(time.RFC3339Nano, expected)
				if parseErr != nil || at.IsZero() {
					return fmt.Errorf("--apply requires --expected-updated-at from the preview")
				}
				opts.ExpectedUpdatedAt = at
			} else if cmd.Flags().Changed("expected-updated-at") {
				return fmt.Errorf("--expected-updated-at requires --apply")
			}
			if cmd.Flags().Changed("merged-pr") || cmd.Flags().Changed("merge-sha") || cmd.Flags().Changed("authorize-merged-close") {
				if opts.MergedPR < 1 || opts.MergeSHA == "" {
					return fmt.Errorf("provide a positive --merged-pr and --merge-sha together")
				}
				if opts.Apply != opts.AuthorizeMergedClose {
					return fmt.Errorf("merged closure requires --apply and --authorize-merged-close together")
				}
				path, err := cmd.Flags().GetString("config")
				if err != nil {
					return err
				}
				loaded, err := config.Load(config.Flags{Config: path})
				if err != nil {
					return err
				}
				opts.Observe = func(ctx context.Context, target string) (vcto.DeploymentObservation, error) {
					// Require the live tip, not mere reachability after a revert.
					return vcto.ObserveDeployment(ctx, loaded.Config, target, "")
				}
			}
			report, err := vcto.CloseWithEvidence(ctx, opts, cmd.ErrOrStderr())
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			if encErr := enc.Encode(report); encErr != nil && err == nil {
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
	f.StringVar(&opts.BundlePath, "bundle", "", "verified acceptance evidence JSON bundle (required)")
	f.StringVar(&opts.LedgerPath, "db", vcto.DefaultLedgerPath, "shared VCTO SQLite ledger for deduplicating closures")
	f.BoolVar(&opts.Apply, "apply", false, "transition the issue to Done instead of previewing")
	f.IntVar(&opts.MergedPR, "merged-pr", 0, "require this merged GitHub PR, its unique issue link and live deployment")
	f.StringVar(&opts.MergeSHA, "merge-sha", "", "pin the full merge commit for --merged-pr")
	f.BoolVar(&opts.AuthorizeMergedClose, "authorize-merged-close", false, "authorize merged PR reconciliation with --apply")
	f.StringVar(&expected, "expected-updated-at", "", "require this issue revision from the preview before updating")
	for _, name := range []string{"linear-team", "owner", "repo", "bundle"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
