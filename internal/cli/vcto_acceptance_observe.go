package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoAcceptanceObserveCmd() *cobra.Command {
	var target, revision string
	cmd := &cobra.Command{
		Use:   "observe",
		Short: "Attest the deployed revision for one target configured under vcto.acceptance.observers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			cfgPath, err := cmd.Flags().GetString("config")
			if err != nil {
				return err
			}
			loaded, err := config.Load(config.Flags{Config: cfgPath})
			if err != nil {
				return err
			}
			observation, err := vcto.ObserveDeployment(ctx, loaded.Config, target, revision)
			if err != nil {
				return err
			}
			raw, err := vcto.EncodeObservation(observation)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), string(raw)); err != nil {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&target, "target", "", "operator-named target from vcto.acceptance.observers (required)")
	cmd.Flags().StringVar(&revision, "revision", "", "attest this specific merged SHA instead of the ref tip (reachable-from-ref)")
	_ = cmd.MarkFlagRequired("target")
	return cmd
}
