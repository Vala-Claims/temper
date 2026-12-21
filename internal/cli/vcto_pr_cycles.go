package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoPRCyclesCmd() *cobra.Command {
	var repo string
	var pr int
	var db string
	var reset bool
	cmd := &cobra.Command{
		Use:   "pr-cycles",
		Short: "Show or reset the bounded remediation cycle record for one PR",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, err := resolveSingleVCTORepo(cmd, repo)
			if err != nil {
				return err
			}
			if pr < 1 {
				return fmt.Errorf("--pr must identify an open pull request")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
			defer cancel()
			out, err := vcto.PRCycleStatus(ctx, target.Repo, pr, db, reset)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&repo, "repo", "", "GitHub owner/repo (defaults to the active repository)")
	flags.IntVar(&pr, "pr", 0, "pull request number")
	flags.StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO ledger holding the cycle record")
	flags.BoolVar(&reset, "reset", false, "clear the escalated pause after operator review (keeps the last fixer)")
	_ = cmd.MarkFlagRequired("pr")
	return cmd
}
