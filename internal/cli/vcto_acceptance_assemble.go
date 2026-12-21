package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoAcceptanceAssembleCmd() *cobra.Command {
	var input string
	cmd := &cobra.Command{
		Use:   "assemble",
		Short: "Assemble a verified acceptance bundle from the output of an acceptance run",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f, err := os.Open(input)
			if err != nil {
				return fmt.Errorf("open assemble input: %w", err)
			}
			defer f.Close()
			in, err := vcto.ParseAssembleInput(f)
			if err != nil {
				return err
			}
			return vcto.WriteAssembledBundle(cmd.OutOrStdout(), in)
		},
	}
	cmd.Flags().StringVar(&input, "input", "", "JSON file describing the acceptance run (required)")
	_ = cmd.MarkFlagRequired("input")
	return cmd
}
