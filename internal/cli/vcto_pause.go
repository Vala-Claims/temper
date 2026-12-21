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

func vctoPauseCmd() *cobra.Command {
	var scope, target, until, reason string
	var confirm bool
	var db string
	cmd := &cobra.Command{Use: "pause", Short: "Pause new dispatches (worker, repository, or factory)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		// Preview-first: without --confirm this renders exactly what would
		// be written and touches nothing. A pause affects NEW dispatches
		// only — running work is never killed by this command.
		if scope == vcto.PauseScopeFactory && cmd.Flags().Changed("target") {
			return fmt.Errorf("factory pauses take no --target; they block every worker and repository")
		}
		p := &vcto.Pause{Scope: scope, Target: target, Reason: reason}
		if until != "" {
			at, err := time.Parse(time.RFC3339, until)
			if err != nil {
				return fmt.Errorf("--until %q is not RFC3339: %w", until, err)
			}
			p.Until = at
		}
		p.CreatedBy = os.Getenv("USER")
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		ledger, err := vcto.OpenLedger(ctx, db)
		if err != nil {
			return err
		}
		defer ledger.Close()
		if !confirm {
			// Validate the shape for the preview, but never persist.
			validated := *p
			if err := vcto.ValidatePause(&validated); err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				WouldSet vcto.Pause `json:"would_set"`
				Note     string     `json:"note"`
			}{validated, "preview only; pass --confirm to write"})
		}
		stored, err := ledger.SetPause(ctx, p, time.Now())
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Pause vcto.Pause `json:"pause"`
			Note  string     `json:"note"`
		}{stored, stored.Describe() + " — new dispatches only; running work is untouched"})
	}}
	cmd.Flags().StringVar(&scope, "scope", "", "worker, repository, or factory (required)")
	cmd.Flags().StringVar(&target, "target", "", "worker ID or OWNER/REPO (factory takes no target)")
	cmd.Flags().StringVar(&until, "until", "", "RFC3339 instant the pause expires (required)")
	cmd.Flags().StringVar(&reason, "reason", "", "why (required; every refusal names it verbatim)")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "write the pause; without it this is a preview")
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO reservation ledger")
	_ = cmd.MarkFlagRequired("scope")
	_ = cmd.MarkFlagRequired("reason")
	_ = cmd.MarkFlagRequired("until")
	cmd.AddCommand(vctoPauseListCmd(), vctoPauseLiftCmd())
	return cmd
}

func vctoPauseListCmd() *cobra.Command {
	var db string
	cmd := &cobra.Command{Use: "list", Short: "Show every active pause", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		ledger, err := vcto.OpenLedger(ctx, db)
		if err != nil {
			return err
		}
		defer ledger.Close()
		pauses, err := ledger.ActivePauses(ctx, time.Now())
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(pauses)
	}}
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO reservation ledger")
	return cmd
}

func vctoPauseLiftCmd() *cobra.Command {
	var scope, target string
	var confirm bool
	var db string
	cmd := &cobra.Command{Use: "lift", Short: "Remove a pause and let dispatches flow again", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		ledger, err := vcto.OpenLedger(ctx, db)
		if err != nil {
			return err
		}
		defer ledger.Close()
		if !confirm {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				WouldLift string `json:"would_lift"`
				Note      string `json:"note"`
			}{scope + (func() string {
				if target != "" {
					return ":" + target
				}
				return ""
			}()), "preview only; pass --confirm to lift"})
		}
		removed, err := ledger.LiftPause(ctx, scope, target, time.Now())
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if !removed {
			return enc.Encode(struct {
				Removed bool   `json:"removed"`
				Note    string `json:"note"`
			}{false, "no active pause for that scope/target; dispatches were already flowing"})
		}
		return enc.Encode(struct {
			Removed bool   `json:"removed"`
			Note    string `json:"note"`
		}{true, "pause lifted; dispatches flow again"})
	}}
	cmd.Flags().StringVar(&scope, "scope", "", "worker, repository, or factory (required)")
	cmd.Flags().StringVar(&target, "target", "", "worker ID or OWNER/REPO (factory takes no target)")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "remove the pause; without it this is a preview")
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO reservation ledger")
	_ = cmd.MarkFlagRequired("scope")
	return cmd
}
