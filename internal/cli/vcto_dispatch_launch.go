package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoDispatchLaunchCmd() *cobra.Command {
	var fixture, profile, db, root, job, worker, model, goal string
	var cursorAddOnOK bool
	cmd := &cobra.Command{Use: "launch", Short: "Start one approved worker build in a Git worktree", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		cfgPath, err := cmd.Flags().GetString("config")
		if err != nil {
			return err
		}
		cfg, err := config.Load(config.Flags{Config: cfgPath})
		if err != nil {
			return err
		}
		f, err := os.Open(fixture)
		if err != nil {
			return err
		}
		defer f.Close()
		quota, err := vcto.ReadHermesDispatchQuota(ctx, profile)
		if err != nil {
			return err
		}
		ledger, err := vcto.OpenLedger(ctx, db)
		if err != nil {
			return err
		}
		defer ledger.Close()
		result, err := vcto.LaunchDispatch(ctx, ledger, cfg.Config, f, quota, root, job, worker, model, goal, cursorAddOnOK)
		if result.Decision.State != "" {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			if encodeErr := enc.Encode(result); encodeErr != nil && err == nil {
				return encodeErr
			}
		}
		return err
	}}
	f := cmd.Flags()
	f.StringVar(&fixture, "workers", "", "operator-approved worker inventory and build scope (JSON)")
	f.StringVar(&profile, "quota-profile", "", "Hermes profile for cached quota")
	f.BoolVar(&cursorAddOnOK, "cursor-add-on-ok", false, "confirm the chosen Cursor model bills to Cursor's untracked $20 add-on usage cap (claude-* and any non composer-*/gpt-* model)")
	f.StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO reservation ledger")
	f.StringVar(&root, "checkout", "", "local Git checkout root matching the enrolled repository")
	f.StringVar(&job, "job", "", "stable job identifier for deduplication")
	f.StringVar(&worker, "worker", "", "explicitly approved worker ID")
	f.StringVar(&model, "model", "", "exact model for the selected worker")
	f.StringVar(&goal, "goal", "", "operator-approved coding goal")
	for _, name := range []string{"workers", "checkout", "job", "worker", "model", "goal"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
