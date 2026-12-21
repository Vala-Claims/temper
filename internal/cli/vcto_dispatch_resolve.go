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
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// vctoDispatchResolveCmd releases a held dispatch claim after the operator
// has verified a failed run against the run store. The happy path records
// the outcome automatically; this is the recovery path when a run reaches a
// terminal state through another route (agent crash, manual resume failure).
//
// The outcome is never operator-invented: it is read from the run store
// (state + id, mirroring the happy path's `state:runID`), and a non-terminal
// or missing run is refused — capacity stays reserved until something has
// actually verified the outcome.
func vctoDispatchResolveCmd() *cobra.Command {
	var (
		job, repo, role, worker string
		runID, db               string
		confirm                 bool
	)
	cmd := &cobra.Command{
		Use:   "resolve",
		Short: "Record a verified run outcome and release a held dispatch claim",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			if !confirm {
				return fmt.Errorf("--confirm is required: resolving releases held worker capacity and is recorded in the ledger")
			}
			cfgPath, err := cmd.Flags().GetString("config")
			if err != nil {
				return err
			}
			loaded, err := config.Load(config.Flags{Config: cfgPath})
			if err != nil {
				return err
			}
			root, err := loaded.Config.WorkspaceRoot()
			if err != nil {
				return err
			}
			mgr, err := run.Open(loaded.Config, root)
			if err != nil {
				return err
			}
			defer mgr.Close()
			stored, err := mgr.Store.GetRun(ctx, runID)
			if err != nil {
				return fmt.Errorf("read run %s: %w", runID, err)
			}
			if stored.ID != runID {
				return fmt.Errorf("run store returned a different run for %s", runID)
			}
			// Only a terminal, verified state may release a claim.
			switch stored.State {
			case run.StateCompleted, run.StateFailed, run.StateCancelled:
			default:
				return fmt.Errorf("run %s is %q, not terminal; capacity stays reserved until the outcome is verified", runID, stored.State)
			}
			req := vcto.DispatchRequest{Repo: repo, Role: role}
			ledger, err := vcto.OpenLedger(ctx, db)
			if err != nil {
				return err
			}
			defer ledger.Close()
			// Same outcome shape as the happy path: state:runID.
			ok, err := ledger.FinishDispatch(ctx, req, job, worker, stored.State+":"+stored.ID)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			if !ok {
				return enc.Encode(map[string]any{
					"state":     "no_claim",
					"message":   "no open claim matched this job and worker; nothing released",
					"run":       stored.ID,
					"run_state": stored.State,
				})
			}
			return enc.Encode(map[string]any{
				"state":     "resolved",
				"run":       stored.ID,
				"run_state": stored.State,
				"outcome":   stored.State + ":" + stored.ID,
				"job":       job,
				"worker":    worker,
			})
		},
	}
	cmd.Flags().StringVar(&job, "job", "", "stable dispatch job identifier (required)")
	cmd.Flags().StringVar(&repo, "repo", "", "GitHub owner/repo of the dispatch (required)")
	cmd.Flags().StringVar(&role, "role", "build", "dispatch role the claim was made under")
	cmd.Flags().StringVar(&worker, "worker", "", "worker ID holding the claim (required)")
	cmd.Flags().StringVar(&runID, "run-id", "", "run whose terminal state verifies the outcome (required)")
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO reservation ledger")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "required: releasing held capacity is recorded in the ledger")
	for _, name := range []string{"job", "repo", "worker", "run-id"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
