package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/store"
)

// vctoRunsListCmd is the read surface for recent work: the run store's
// newest runs projected for the work panel. Read-only — it opens the store
// the way every other command does and lists exactly what it holds.
func vctoRunsListCmd() *cobra.Command {
	var rootPath string
	var limit int
	cmd := &cobra.Command{Use: "list", Short: "List recent runs from the run store", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cfgPath, err := cmd.Flags().GetString("config")
		if err != nil {
			return err
		}
		cfg, err := config.Load(config.Flags{Config: cfgPath})
		if err != nil {
			return err
		}
		root := rootPath
		if root == "" {
			root = cfg.Config.Workspace.Root
		}
		mgr, err := run.Open(cfg.Config, root)
		if err != nil {
			return err
		}
		defer mgr.Close()
		runs, err := mgr.Store.ListRecent(ctx, limit)
		if err != nil {
			return err
		}
		items := make([]runListItem, 0, len(runs))
		for _, r := range runs {
			item := runListItem{Run: r}
			evs, err := mgr.Store.ListEvents(ctx, r.ID)
			if err != nil {
				return err
			}
			item.PendingPrompts, item.Draft = run.PendingInput(evs)
			items = append(items, item)
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}}
	cmd.Flags().StringVar(&rootPath, "root", "", "workspace root holding the run store (defaults to the configured workspace)")
	cmd.Flags().IntVar(&limit, "limit", 20, "how many runs to list (1-1000)")
	return cmd
}

func vctoRunsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "runs", Short: "Inspect runs from the run store", Args: cobra.NoArgs}
	cmd.AddCommand(vctoRunsListCmd())
	return cmd
}

// runListItem is the work-panel projection of a stored run: the run row plus
// the operator prompt state derived from its journal, so the console can show
// what is still waiting to reach the agent without a second command.
type runListItem struct {
	store.Run
	PendingPrompts int    `json:"pending_prompts,omitempty"`
	Draft          string `json:"draft,omitempty"`
}
