package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoDispatchCmd() *cobra.Command {
	var fixture, asOf, hermesProfile, db, checkout string
	var hermesQuota bool
	var decider, cursorAddOnOK bool
	var goal, models string
	cmd := &cobra.Command{Use: "dispatch", Short: "Preview quota-aware worker selection without starting a run", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if cmd.Flags().Changed("hermes-profile") && !hermesQuota {
			return fmt.Errorf("--hermes-profile requires --hermes-quota")
		}
		if (cmd.Flags().Changed("goal") || cmd.Flags().Changed("models") || cmd.Flags().Changed("cursor-add-on-ok")) && !decider {
			return fmt.Errorf("--goal, --models and --cursor-add-on-ok participate only with --decider")
		}
		if decider && !cmd.Flags().Changed("goal") {
			return fmt.Errorf("--decider ranks harnesses against the job context, which --goal provides")
		}
		now := time.Now()
		if cmd.Flags().Changed("as-of") {
			parsed, err := time.Parse(time.RFC3339Nano, asOf)
			if err != nil {
				return fmt.Errorf("--as-of: %w", err)
			}
			now = parsed
		}
		cfgPath, err := cmd.Flags().GetString("config")
		if err != nil {
			return err
		}
		cfg, err := config.Load(config.Flags{Config: cfgPath})
		if err != nil {
			return err
		}
		var advisor *vcto.DispatchAdvisor
		if decider {
			advisor, err = buildDispatchAdvisor(cfg.Config, goal, models, cursorAddOnOK)
			if err != nil {
				return err
			}
		}
		f, err := os.Open(fixture)
		if err != nil {
			return fmt.Errorf("open dispatch fixture: %w", err)
		}
		defer f.Close()
		// Pauses render in the preview exactly as they will refuse the
		// launch: one ledger-held truth, same words.
		var pauses []vcto.Pause
		{
			ledgerCtx, ledgerCancel := context.WithTimeout(cmd.Context(), 15*time.Second)
			pauseLedger, ledgerErr := vcto.OpenLedger(ledgerCtx, db)
			if ledgerErr != nil {
				ledgerCancel()
				return ledgerErr
			}
			pauses, ledgerErr = pauseLedger.ActivePauses(ledgerCtx, time.Now())
			pauseLedger.Close()
			ledgerCancel()
			if ledgerErr != nil {
				return ledgerErr
			}
		}
		var occ *vcto.OccupancyOpts
		if strings.TrimSpace(checkout) != "" {
			occ = &vcto.OccupancyOpts{Checkout: checkout}
		}
		preview := func(r io.Reader, quota *vcto.DispatchQuota, advisor *vcto.DispatchAdvisor) (vcto.DispatchDecision, error) {
			if occ != nil {
				return vcto.ReadDispatchPreviewFullWithOccupancy(r, cfg.Config, now, quota, advisor, pauses, occ)
			}
			return vcto.ReadDispatchPreviewFull(r, cfg.Config, now, quota, advisor, pauses)
		}
		var decision vcto.DispatchDecision
		if hermesQuota {
			quota, loadErr := vcto.ReadHermesDispatchQuota(cmd.Context(), hermesProfile)
			if loadErr != nil {
				return loadErr
			}
			// Evaluate freshness after collecting the snapshot unless time was pinned.
			if !cmd.Flags().Changed("as-of") {
				now = time.Now()
			}
			decision, err = preview(f, &quota, advisor)
		} else {
			decision, err = preview(f, nil, advisor)
		}
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(decision)
	}}
	cmd.Flags().StringVar(&fixture, "fixture", "", "worker status JSON fixture (required)")
	cmd.Flags().StringVar(&checkout, "checkout", "", "local Git checkout root for live occupancy probing")
	cmd.Flags().StringVar(&asOf, "as-of", "", "decision time in RFC3339 (defaults to now)")
	cmd.Flags().BoolVar(&hermesQuota, "hermes-quota", false, "use cached quota from the Hermes quota plugin instead of fixture quota")
	cmd.Flags().StringVar(&hermesProfile, "hermes-profile", "", "optional Hermes profile for --hermes-quota")
	cmd.Flags().BoolVar(&decider, "decider", false, "consult the configured advisory decision model for a harness suggestion")
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO reservation ledger consulted for active pauses")
	cmd.Flags().StringVar(&goal, "goal", "", "the job context the harness suggestion is ranked against (required with --decider)")
	cmd.Flags().StringVar(&models, "models", "", "declared harness candidates WORKER=MODEL,WORKER=MODEL (gate-refused workers and Cursor add-on-metered models without --cursor-add-on-ok are excluded)")
	cmd.Flags().BoolVar(&cursorAddOnOK, "cursor-add-on-ok", false, "confirm the Cursor candidate model bills to Cursor's untracked $20 add-on usage cap")

	_ = cmd.MarkFlagRequired("fixture")
	cmd.AddCommand(vctoDispatchLaunchCmd())
	cmd.AddCommand(vctoDispatchResolveCmd())
	cmd.AddCommand(vctoDispatchClaimsCmd())
	return cmd
}

// vctoDispatchClaimsCmd is the read surface the work panel consumes: every
// dispatch reservation row, held claims first in spirit — with held claims
// flagged and finished claims carrying their recorded outcome.
func vctoDispatchClaimsCmd() *cobra.Command {
	var db string
	cmd := &cobra.Command{Use: "claims", Short: "List every dispatch reservation in the ledger", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
		defer cancel()
		ledger, err := vcto.OpenLedger(ctx, db)
		if err != nil {
			return err
		}
		defer ledger.Close()
		claims, err := ledger.DispatchClaims(ctx)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(claims)
	}}
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO reservation ledger")
	return cmd
}

// buildDispatchAdvisor resolves the --decider harness consultation from
// flags and config: the configured decider entry plus the operator-declared
// WORKER=MODEL candidate map and job context.
func buildDispatchAdvisor(cfg config.Config, goal, models string, cursorAddOnOK bool) (*vcto.DispatchAdvisor, error) {
	decider, enabled, err := vcto.ResolveDecider(cfg)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, fmt.Errorf("--decider requires a vcto.decider configuration entry (check temper vcto decider status)")
	}
	declared := map[string]string{}
	for _, pair := range strings.Split(models, ",") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		worker, model, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, fmt.Errorf("--models entries are WORKER=MODEL pairs: %q", pair)
		}
		if _, duplicate := declared[worker]; duplicate {
			return nil, fmt.Errorf("--models declares worker %q twice", worker)
		}
		declared[worker] = model
	}
	return vcto.NewDispatchAdvisor(decider, nil, declared, goal, cursorAddOnOK)
}
