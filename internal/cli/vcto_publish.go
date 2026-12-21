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
	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoPublishCmd() *cobra.Command {
	var opts vcto.PublishOptions
	var root string
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Commit, push, and open a GitHub PR from a completed dispatched run",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			cfgPath, err := cmd.Flags().GetString("config")
			if err != nil {
				return err
			}
			cfg, err := config.Load(config.Flags{Config: cfgPath})
			if err != nil {
				return err
			}
			if root == "" {
				root, err = os.Getwd()
				if err != nil {
					return fmt.Errorf("resolve checkout root: %w", err)
				}
			}
			published, err := vcto.PublishPR(ctx, cfg.Config, root, opts)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(published)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&opts.RunID, "run-id", "", "run identifier returned by `temper vcto dispatch launch` (required)")
	flags.StringVar(&opts.Title, "title", "", "PR title (required)")
	flags.StringVar(&opts.Body, "body", "", "PR body (defaults to the title when empty)")
	flags.StringVar(&opts.Base, "base", "", "target base branch for the PR (required)")
	flags.StringVar(&opts.Issue, "issue", "", "Linear issue this run implements (e.g. DEV-123): names the branch temper/<issue>-<run-id> so `handoff` can link the PR — required for any full-cycle pass")
	flags.BoolVar(&opts.Draft, "draft", false, "open the PR in draft state")
	flags.StringVar(&opts.Author, "author", "", "git author/committer name for the commit (default: Git identity)")
	flags.StringVar(&opts.Email, "email", "", "git author/committer email for the commit (default: Git identity)")
	flags.StringVar(&root, "checkout", "", "checkout root containing the run's workspace (default: current directory)")
	for _, name := range []string{"run-id", "title", "base"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}