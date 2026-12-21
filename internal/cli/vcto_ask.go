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

// vctoAskCmd answers one operator question strictly from the stores (#85):
// deterministic facts first (cached sync, pauses, held claims, recent
// runs), then a single bounded completion from the configured provider over
// those facts with a locked read-only prompt. There is no write path: an
// intent that needs a change is answered with the exact CLI command, never
// executed.
func vctoAskCmd() *cobra.Command {
	var repos, teams []string
	var db, providerName, model string
	var limit int
	cmd := &cobra.Command{Use: "ask QUESTION", Short: "Read-only status question over the stores, answered by the configured model", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		question := args[0]
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		selected, _, err := resolveVCTOReposWithSource(cmd, repos)
		if err != nil {
			return err
		}
		scope, err := vcto.Enroll(selected, teams)
		if err != nil {
			return err
		}
		ledger, err := vcto.OpenLedger(ctx, db)
		if err != nil {
			return err
		}
		defer ledger.Close()
		facts, caveats, err := vcto.GatherAskFacts(ctx, ledger, scope, time.Now())
		if err != nil {
			return err
		}
		var runs []string
		cfg, cfgErr := config.Load(config.Flags{})
		if cfgErr == nil {
			root := cfg.Config.Workspace.Root
			if mgr, openErr := run.Open(cfg.Config, root); openErr == nil {
				recent, listErr := mgr.Store.ListRecent(ctx, limit)
				mgr.Close()
				if listErr == nil {
					for _, r := range recent {
						runs = append(runs, fmt.Sprintf("%s · %s · %s · %s", r.ID, r.State, r.Agent+"/"+r.Model, r.Goal))
					}
				}
			}
		}
		answer, providerID, modelID, askErr := vcto.AskCompletion(ctx, cfg.Config, providerName, model, question, facts, caveats, runs)
		if askErr != nil {
			return askErr
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(vcto.AskResult{Question: question, Facts: facts, Answer: answer, Provider: providerID, Model: modelID, Caveats: caveats})
	}}
	cmd.Flags().StringSliceVar(&repos, "repo", nil, "enrolled GitHub owner/repo (flag > config > git origin > default)")
	cmd.Flags().StringSliceVar(&teams, "linear-team", nil, "enrolled Linear team UUID (repeatable)")
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO SQLite ledger")
	cmd.Flags().StringVar(&providerName, "provider", "ollama", "provider answering the question (read use only)")
	cmd.Flags().StringVar(&model, "model", "", "exact model; defaults to the provider's first listed model")
	cmd.Flags().IntVar(&limit, "runs", 5, "recent runs carried as facts (1-100)")
	return cmd
}
