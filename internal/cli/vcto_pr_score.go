package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoPRScoreCmd() *cobra.Command {
	var db, runs, workers, asOf string
	var window time.Duration
	cmd := &cobra.Command{
		Use:   "pr-score",
		Short: "Advisory per-worker scoring from verified outcomes, latency and observed cost",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := os.Lstat(db); err != nil {
				return fmt.Errorf("no shared VCTO ledger at %s; nothing to score", db)
			}
			f, err := os.Open(workers)
			if err != nil {
				return err
			}
			f.Close()
			ledger, err := vcto.OpenLedger(cmd.Context(), db)
			if err != nil {
				return err
			}
			defer ledger.Close()
			now := time.Now().UTC()
			if asOf != "" {
				at, parseErr := time.Parse(time.RFC3339Nano, asOf)
				if parseErr != nil || at.IsZero() {
					return fmt.Errorf("--as-of must be an RFC3339 timestamp")
				}
				now = at.UTC()
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			report, err := vcto.LoadWorkerPerformance(ctx, now, window, ledger, vcto.PerformanceLoadOptions{
				RunsDBPath: runs, WorkersPath: workers,
			})
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(report)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&db, "db", vcto.DefaultLedgerPath, "existing shared VCTO ledger with the verified evidence")
	flags.StringVar(&runs, "runs", "", "Temper run store (temper.db) for latency and observed cost")
	flags.StringVar(&workers, "workers", "", "worker inventory JSON")
	flags.DurationVar(&window, "window", 168*time.Hour, "scoring time window")
	flags.StringVar(&asOf, "as-of", "", "evaluation time in RFC3339 (defaults to now)")
	_ = cmd.MarkFlagRequired("workers")
	return cmd
}
