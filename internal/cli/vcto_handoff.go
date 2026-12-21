package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoHandoffCmd() *cobra.Command {
	var profile, team, repo, owner, db, expected, head string
	var pr int
	var apply bool
	cmd := &cobra.Command{Use: "handoff ISSUE", Short: "Preview or link an open PR and move its Linear issue to In Review", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		var ledger *vcto.Ledger
		var at time.Time
		if apply {
			var err error
			at, err = time.Parse(time.RFC3339Nano, expected)
			if err != nil || at.IsZero() {
				return fmt.Errorf("--apply requires --expected-updated-at from the preview")
			}
			ledger, err = vcto.OpenLedger(ctx, db)
			if err != nil {
				return err
			}
			defer ledger.Close()
		} else if cmd.Flags().Changed("expected-updated-at") {
			return fmt.Errorf("--expected-updated-at requires --apply")
		}
		result, err := vcto.HandoffPR(ctx, ledger, profile, args[0], team, repo, owner, pr, head, at, cmd.ErrOrStderr())
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	}}
	f := cmd.Flags()
	f.StringVar(&profile, "profile", "default", "Linear MCP OAuth profile")
	f.StringVar(&team, "linear-team", "", "expected Linear team UUID")
	f.StringVar(&repo, "repo", "", "explicitly mapped GitHub owner/repo")
	f.StringVar(&owner, "owner", "", "expected Linear assignee UUID")
	f.IntVar(&pr, "pr", 0, "open GitHub PR number")
	f.StringVar(&head, "head", "", "expected full PR head SHA")
	f.BoolVar(&apply, "apply", false, "link the PR and move the issue instead of previewing")
	f.StringVar(&expected, "expected-updated-at", "", "expected issue timestamp from the preview")
	f.StringVar(&db, "db", vcto.DefaultLedgerPath, "shared SQLite ledger for deduplicating updates")
	for _, flag := range []string{"linear-team", "repo", "owner", "pr", "head"} {
		_ = cmd.MarkFlagRequired(flag)
	}
	return cmd
}
