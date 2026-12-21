package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoScheduleCmd() *cobra.Command {
	var opts vcto.ScheduleOptions
	cmd := &cobra.Command{
		Use:   "schedule",
		Short: "Request reviews and run protected merges across a repository's open PRs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Minute)
			defer cancel()
			resolved, err := resolveSingleVCTORepo(cmd, opts.Repo)
			if err != nil {
				return err
			}
			opts.Repo = resolved.Repo
			if opts.Apply {
				token, err := slackToken()
				if err != nil {
					return err
				}
				opts.SlackToken = token
			}
			report, err := vcto.ScheduleReviews(ctx, opts)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			if encErr := enc.Encode(report); encErr != nil {
				return encErr
			}
			for _, pr := range report.PRs {
				if pr.Action == "error" {
					return fmt.Errorf("one or more PRs reported errors (first: #%d %s)", pr.Number, pr.Error)
				}
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&opts.Repo, "repo", "", "GitHub owner/repo (default: flag > config > git origin > shipped default)")
	flags.StringSliceVar(&opts.TrustedBots, "trusted-bot", nil, "explicit GitHub bot login allowed to qualify (repeatable)")
	flags.StringVar(&opts.Channel, "channel", "", "Slack review channel ID (required for --apply)")
	flags.StringVar(&opts.Reviewer, "reviewer", "", "Slack user ID of the operator-selected independent reviewer (required for --apply)")
	flags.StringVar(&opts.LedgerPath, "db", vcto.DefaultLedgerPath, "shared VCTO SQLite ledger")
	flags.DurationVar(&opts.EscalateAfter, "escalate-after", 24*time.Hour, "send one threaded reminder after this interval; zero disables escalation")
	flags.IntVar(&opts.MaxPRs, "max-prs", 25, "maximum open PRs to inspect in one pass (1-100)")
	flags.BoolVar(&opts.Apply, "apply", false, "perform the review requests and protected merges instead of previewing")
	flags.BoolVar(&opts.MergeAuthorized, "merge-authorized", false, "with --apply, also run protected merges for PRs whose gate is green; without it, merges are previewed only")
	return cmd
}
