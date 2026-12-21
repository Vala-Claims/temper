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

func vctoIssuesCmd() *cobra.Command {
	var repos, teams []string
	var dbPath string
	cmd := &cobra.Command{
		Use:   "issues",
		Short: "List open Linear issues from the last sync by identifier and title",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(repos) == 0 || len(teams) == 0 {
				return fmt.Errorf("issues requires --repo and --linear-team matching the last sync")
			}
			scope, err := vcto.Enroll(repos, teams)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			ledger, err := vcto.OpenLedger(ctx, dbPath)
			if err != nil {
				return err
			}
			defer ledger.Close()
			choices, err := ledger.IssueChoices(ctx, scope)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(choices)
		},
	}
	cmd.Flags().StringSliceVar(&repos, "repo", nil, "enrolled GitHub repository (repeatable; must match the last sync)")
	cmd.Flags().StringSliceVar(&teams, "linear-team", nil, "enrolled Linear team UUID (repeatable; must match the last sync)")
	cmd.Flags().StringVar(&dbPath, "db", vcto.DefaultLedgerPath, "path to the local VCTO SQLite ledger")
	return cmd
}
