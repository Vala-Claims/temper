package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoSyncCmd() *cobra.Command {
	return newVCTOSyncCmd(vcto.ReadGitHub, vcto.OpenLinearMCPReader)
}

func newVCTOSyncCmd(github func(context.Context, string) ([]vcto.ObservedPR, error), linear func(context.Context, string, io.Writer) (func(context.Context, string) ([]vcto.ObservedIssue, error), func() error, error)) *cobra.Command {
	var repos, teams []string
	var dbPath, profile, workersPath, checkoutPath, outputPath string
	var operationsWatchPath, operationsRunsPath string
	var cached, history, operations bool
	var window string
	cmd := &cobra.Command{
		Use: "sync", Short: "Read enrolled GitHub and Linear scopes and emit an observe-only snapshot", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if operationsWatchPath != "" || operationsRunsPath != "" {
				operations = true
			}
			if history && (operations || operationsWatchPath != "" || operationsRunsPath != "") {
				return fmt.Errorf("--history returns stored facts only; drop operations flags")
			}
			if history && cached {
				return fmt.Errorf("--history reads the ledger's history rows directly; drop --cached")
			}
			if history && workersPath != "" {
				return fmt.Errorf("--history returns stored facts only; the --workers inventory is a live-read input")
			}
			if history && checkoutPath != "" {
				return fmt.Errorf("--history returns stored facts only; the --checkout probe is a live-read input")
			}
			if history && outputPath != "" {
				return fmt.Errorf("--history writes to stdout only; drop --output")
			}
			windowDur := 48 * time.Hour
			if cmd.Flags().Changed("window") {
				parsed, err := time.ParseDuration(window)
				if err != nil || windowDur <= 0 {
					return fmt.Errorf("--window: %w", fmt.Errorf("not a positive duration: %q", window))
				}
				windowDur = parsed
			}
			selected, source, err := resolveVCTOReposWithSource(cmd, repos)
			if err != nil {
				return err
			}
			scope, err := vcto.Enroll(selected, teams)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			ledger, err := vcto.OpenLedger(ctx, dbPath)
			if err != nil {
				return err
			}
			defer ledger.Close()
			if history {
				series, err := ledger.SnapshotHistory(ctx, scope, windowDur, time.Now())
				if err != nil {
					return err
				}
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(struct {
					Window        string              `json:"window"`
					EnrolledRepos []string            `json:"enrolled_repos"`
					EnrolledTeams []string            `json:"enrolled_teams"`
					Series        []vcto.SnapshotFact `json:"series"`
				}{windowDur.String(), selected, teams, series})
			}
			var view vcto.ReconcileView
			if cached {
				view, err = ledger.Cached(ctx, scope, time.Now())
			} else {
				read, closeSession, openErr := linear(ctx, profile, cmd.ErrOrStderr())
				if openErr != nil {
					return openErr
				}
				defer closeSession()
				view, err = vcto.Reconcile(ctx, ledger, scope, time.Now(), github, read)
			}
			if err != nil {
				return err
			}
			view.ActiveRepo = selected[0]
			view.ActiveSource = source
			view.EnrolledRepos = selected
			view.EnrolledTeams = teams
			if workersPath != "" {
				f, openErr := os.Open(workersPath)
				if openErr != nil {
					return openErr
				}
				defer f.Close()
				workers, readErr := vcto.ReadWorkerInventory(f)
				if readErr != nil {
					return readErr
				}
				if checkoutPath != "" {
					sessions, probeErr := vcto.ProbeExternalSessions(ctx, checkoutPath)
					if probeErr != nil {
						return probeErr
					}
					view.ExternalSessions = sessions
					workers = vcto.ApplyOccupancy(workers, view.ActiveRepo, checkoutPath, sessions)
				}
				view.Workers = vcto.SummarizeWorkers(workers, time.Now())
			}
			if operations {
				watchPath := operationsWatchPath
				if watchPath == "" {
					if candidate := vcto.DefaultOperationsWatchPath(); candidate != "" {
						if _, statErr := os.Stat(candidate); statErr == nil {
							watchPath = candidate
						}
					}
				}
				runsPath := operationsRunsPath
				if runsPath == "" && checkoutPath != "" {
					candidate := filepath.Join(checkoutPath, ".temper", "temper.db")
					if _, statErr := os.Stat(candidate); statErr == nil {
						runsPath = candidate
					}
				}
				claims, claimErr := ledger.DispatchClaims(ctx)
				if claimErr != nil {
					return claimErr
				}
				metrics, metricsErr := vcto.LoadOperationsMetrics(ctx, time.Now(), windowDur, vcto.OperationsLoadOptions{
					WatchPath: watchPath, RunsDBPath: runsPath, Claims: claims, Workers: view.Workers,
				})
				if metricsErr != nil {
					return fmt.Errorf("operations metrics: %w", metricsErr)
				}
				view.Operations = &metrics
				automation, automationErr := vcto.LoadAutomationSnapshot(ctx, ledger, scope, claims, time.Now())
				if automationErr != nil {
					return fmt.Errorf("automation snapshot: %w", automationErr)
				}
				view.Automation = &automation
			}
			if !cached {
				// Live syncs append one honest history row: the counts mirror
				// the emitted snapshot, keyed scope+minute so a rerun
				// replaces rather than duplicates. A failed append fails the
				// sync loudly — silent chart gaps are worse than an error.
				if _, err := ledger.AppendSnapshotFact(ctx, scope, view.Fact(), view.Workers); err != nil {
					return fmt.Errorf("append snapshot history: %w", err)
				}
			}
			out := io.Writer(cmd.OutOrStdout())
			if outputPath != "" {
				f, openErr := os.OpenFile(outputPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
				if openErr != nil {
					return openErr
				}
				defer f.Close()
				out = f
			}
			fileEnc := json.NewEncoder(out)
			fileEnc.SetIndent("", "  ")
			return fileEnc.Encode(view)
		},
	}
	cmd.Flags().StringSliceVar(&repos, "repo", nil, "override the configured repository (repeatable; first is active)")
	cmd.Flags().StringSliceVar(&teams, "linear-team", nil, "enrolled Linear team UUID (repeatable)")
	cmd.Flags().StringVar(&profile, "profile", "default", "Linear MCP OAuth profile (same as vcto linear connect)")
	cmd.Flags().StringVar(&dbPath, "db", vcto.DefaultLedgerPath, "path to the local VCTO SQLite ledger")
	cmd.Flags().BoolVar(&cached, "cached", false, "read last complete observation without contacting GitHub or Linear")
	cmd.Flags().StringVar(&workersPath, "workers", "", "optional worker inventory JSON to summarize in the snapshot")
	cmd.Flags().StringVar(&checkoutPath, "checkout", "", "local Git checkout root; with --workers, probes live IDE occupancy")
	cmd.Flags().BoolVar(&operations, "operations", false, "include read-only operations metrics from watch checkpoint, ledger and run store")
	cmd.Flags().StringVar(&operationsWatchPath, "watch-state", "", "PR watcher checkpoint for --operations (defaults to ~/.config/temper/vcto/pr-watch.json when present)")
	cmd.Flags().StringVar(&operationsRunsPath, "runs-db", "", "Temper run store SQLite for --operations (defaults to <checkout>/.temper/temper.db when present)")
	cmd.Flags().BoolVar(&history, "history", false, "return the stored snapshot fact series instead of syncing")
	cmd.Flags().StringVar(&window, "window", "48h", "history window (Go duration, e.g. 24h, 48h, 168h)")
	cmd.Flags().StringVar(&outputPath, "output", "", "write the snapshot JSON to this path instead of stdout")
	return cmd
}
