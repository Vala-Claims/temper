package cli

import (
	"context"
	"encoding/json"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoReviewCmd() *cobra.Command {
	var repo string
	var number int
	var bots []string
	cmd := &cobra.Command{Use: "review", Short: "Inspect GitHub pull request readiness without changing it", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 45*time.Second)
		defer cancel()
		resolved, err := resolveSingleVCTORepo(cmd, repo)
		if err != nil {
			return err
		}
		gate, err := vcto.InspectReviewGate(ctx, resolved.Repo, number, bots)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(gate)
	}}
	cmd.Flags().StringVar(&repo, "repo", "", "GitHub owner/repo (default: flag > config > git origin > shipped default)")
	cmd.Flags().IntVar(&number, "pr", 0, "pull request number (required)")
	cmd.Flags().StringSliceVar(&bots, "trusted-bot", nil, "explicit GitHub bot login allowed to qualify (repeatable)")
	_ = cmd.MarkFlagRequired("pr")
	cmd.AddCommand(vctoReviewActionCmd(true), vctoReviewActionCmd(false))
	cmd.AddCommand(vctoReviewOverrideCmd())
	return cmd
}
