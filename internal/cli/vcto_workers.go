package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoWorkersCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workers",
		Short: "Inspect worker inventory and live occupancy",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(vctoWorkersProbeCmd(), vctoWorkersHealthCmd(), vctoWorkersCheckCmd())
	return cmd
}

func vctoWorkersProbeCmd() *cobra.Command {
	var checkout, repo, workersPath string
	cmd := &cobra.Command{
		Use:   "probe",
		Short: "Probe live IDE and sidecar sessions against a Git checkout",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			checkout = strings.TrimSpace(checkout)
			if checkout == "" {
				return fmt.Errorf("--checkout is required")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			sessions, err := vcto.ProbeExternalSessions(ctx, checkout)
			if err != nil {
				return err
			}
			report := vcto.OccupancyReport{
				ObservedAt:       time.Now().UTC(),
				Checkout:         checkout,
				ExternalSessions: sessions,
			}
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
				targetRepo := repo
				if targetRepo == "" && len(workers) > 0 {
					for _, w := range workers {
						if len(w.Repos) > 0 {
							targetRepo = w.Repos[0]
							break
						}
					}
				}
				workers = vcto.ApplyOccupancy(workers, targetRepo, checkout, sessions)
				report.Workers = vcto.SummarizeWorkers(workers, time.Now())
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(report)
		},
	}
	cmd.Flags().StringVar(&checkout, "checkout", "", "local Git checkout root (required)")
	cmd.Flags().StringVar(&repo, "repo", "", "optional enrolled repository for merged worker active counts")
	cmd.Flags().StringVar(&workersPath, "workers", "", "optional worker inventory JSON to merge occupancy into")
	_ = cmd.MarkFlagRequired("checkout")
	return cmd
}

func vctoWorkersHealthCmd() *cobra.Command {
	var workersPath, sparkURL string
	var validFor, interval time.Duration
	var once, dryRun bool
	cmd := &cobra.Command{
		Use:   "health",
		Short: "Probe worker binaries and auth and atomically refresh inventory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if validFor <= 0 || validFor > 24*time.Hour {
				return fmt.Errorf("--valid-for must be between 1s and 24h")
			}
			opts := vcto.WorkerHealthOptions{WorkersPath: workersPath, DryRun: dryRun, ValidFor: validFor, SparkURL: sparkURL}
			runOnce := func() (vcto.WorkerHealthReport, error) {
				report, err := vcto.RefreshWorkerHealth(cmd.Context(), opts)
				if !report.ObservedAt.IsZero() || len(report.Workers) > 0 {
					enc := json.NewEncoder(cmd.OutOrStdout())
					_ = enc.Encode(report)
				}
				return report, err
			}
			if once {
				_, err := runOnce()
				return err
			}
			for {
				if _, err := runOnce(); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), err)
				}
				select {
				case <-cmd.Context().Done():
					return nil
				case <-time.After(interval):
				}
			}
		},
	}
	defaultWorkers := ""
	if home, err := os.UserHomeDir(); err == nil {
		defaultWorkers = filepath.Join(home, ".config", "temper", "vcto", "workers.json")
	}
	cmd.Flags().StringVar(&workersPath, "workers", defaultWorkers, "worker inventory JSON path")
	cmd.Flags().BoolVar(&once, "once", false, "run one health pass and exit")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "probe and print report without writing inventory")
	cmd.Flags().DurationVar(&validFor, "valid-for", 30*time.Minute, "freshness window written to refreshed workers (max 24h)")
	cmd.Flags().StringVar(&sparkURL, "spark-url", os.Getenv("TEMPER_SPARK_URL"), "optional Spark OpenAI endpoint for provider reachability checks")
	cmd.Flags().DurationVar(&interval, "interval", 10*time.Minute, "delay between passes when --once is not set")
	return cmd
}

func vctoWorkersCheckCmd() *cobra.Command {
	var host, user, remoteDir, identityFile, knownHosts string
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Preflight a remote SSH worker: reachability and toolchain minimums",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w := vcto.SSHWorker{Host: host, User: user, RemoteDir: remoteDir, IdentityFile: identityFile, KnownHostsFile: knownHosts}
			if !w.Remote() {
				return fmt.Errorf("--host is required")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			if _, err := w.Capture(ctx, "true"); err != nil {
				return fmt.Errorf("ssh to %s: %w", w.Target(), err)
			}
			missing := vcto.CheckRemoteToolchain(ctx, w)
			for _, m := range missing {
				fmt.Fprintf(cmd.ErrOrStderr(), "missing on %s: %s\n", w.Target(), m)
			}
			if len(missing) > 0 {
				return fmt.Errorf("%d toolchain item(s) missing on %s", len(missing), w.Target())
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s ready (host=%s)\n", w.Target(), w.Target())
			return nil
		},
	}
	cmd.Flags().StringVar(&host, "host", "", "remote ssh target (e.g. worker-1)")
	cmd.Flags().StringVar(&user, "user", "", "ssh user (default: from --host)")
	cmd.Flags().StringVar(&remoteDir, "workdir", "", "remote repo root")
	cmd.Flags().StringVar(&identityFile, "identity", "", "ssh identity file path")
	cmd.Flags().StringVar(&knownHosts, "known-hosts", "", "pinned known_hosts file")
	return cmd
}
