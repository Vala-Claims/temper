package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoReviewActionCmd(notify bool) *cobra.Command {
	var repo, head, channel, reviewer, db string
	var number int
	var after time.Duration
	var apply bool
	name, short := "merge", "Merge a reviewed PR at an explicitly approved head"
	if notify {
		name, short = "remind", "Request independent review or send one threaded escalation"
	}
	cmd := &cobra.Command{Use: name, Short: short, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
		defer cancel()
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		bots, err := cmd.Flags().GetStringSlice("trusted-bot")
		if err != nil {
			return err
		}
		if !apply {
			gate, err := vcto.InspectReviewGate(ctx, repo, number, bots)
			if err != nil {
				return err
			}
			if gate.Head != head {
				return fmt.Errorf("current PR head differs from expected head")
			}
			return enc.Encode(gate)
		}
		if !notify {
			sha, err := vcto.ProtectedMerge(ctx, repo, number, head, bots)
			if err != nil {
				return err
			}
			return enc.Encode(map[string]string{"state": "merged", "merge_commit": sha})
		}
		token, err := slackToken()
		if err != nil {
			return err
		}
		ledger, err := vcto.OpenLedger(ctx, db)
		if err != nil {
			return err
		}
		defer ledger.Close()
		gate, err := vcto.InspectReviewGate(ctx, repo, number, bots)
		if err != nil {
			return err
		}
		if gate.Head != head {
			return fmt.Errorf("current PR head differs from expected head")
		}
		notice, err := vcto.NotifyReview(ctx, ledger, gate, channel, reviewer, token, after)
		if err != nil {
			return err
		}
		return enc.Encode(notice)
	}}
	flags := cmd.Flags()
	flags.StringVar(&repo, "repo", "", "GitHub owner/repo")
	flags.IntVar(&number, "pr", 0, "pull request number")
	flags.StringVar(&head, "head", "", "expected full PR head SHA")
	flags.BoolVar(&apply, "apply", false, "perform the action instead of reporting readiness")
	flags.StringSlice("trusted-bot", nil, "explicit GitHub bot login allowed to qualify (repeatable)")
	for _, f := range []string{"repo", "pr", "head"} {
		_ = cmd.MarkFlagRequired(f)
	}
	if notify {
		flags.StringVar(&channel, "channel", "", "Slack review channel ID")
		flags.StringVar(&reviewer, "reviewer", "", "Slack user ID of the operator-selected independent reviewer")
		flags.StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO SQLite ledger for notification deduplication")
		flags.DurationVar(&after, "escalate-after", 24*time.Hour, "send one threaded reminder after this interval; zero disables escalation")
		_ = cmd.MarkFlagRequired("channel")
		_ = cmd.MarkFlagRequired("reviewer")
	}
	return cmd
}
