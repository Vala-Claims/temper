package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoLinearCmd(connect func(context.Context, string, io.Writer) (vcto.LinearMCPConnection, error)) *cobra.Command {
	group := &cobra.Command{Use: "linear", Short: "Connect VCTO to Linear"}
	group.AddCommand(vctoLinearConnectCmd(connect), vctoLinearStatusCmd(connect), vctoLinearDirectoryCmd())
	return group
}

func vctoLinearConnectCmd(connect func(context.Context, string, io.Writer) (vcto.LinearMCPConnection, error)) *cobra.Command {
	var profile string
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Authorize and verify Linear's read/write MCP server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			result, err := connect(ctx, profile, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(result)
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "default", "separate OAuth profile for each Linear workspace")
	return cmd
}

func vctoLinearStatusCmd(inspect func(context.Context, string, io.Writer) (vcto.LinearMCPConnection, error)) *cobra.Command {
	var profile string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Verify the Linear MCP OAuth session without invoking issue tools",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			result, err := inspect(ctx, profile, cmd.ErrOrStderr())
			if err != nil {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				_ = enc.Encode(map[string]any{"connected": false, "reason": err.Error()})
				return nil
			}
			cred := fmt.Sprintf("profile=%s endpoint=%s tools=%d", profile, result.Endpoint, len(result.Tools))
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(map[string]any{"connected": true, "credential": cred, "tools": result.Tools})
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "default", "Linear MCP OAuth profile (same as vcto sync --profile)")
	return cmd
}

func vctoLinearDirectoryCmd() *cobra.Command {
	var profile string
	cmd := &cobra.Command{
		Use:   "directory",
		Short: "List Linear teams and members by name",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			dir, err := vcto.ListLinearDirectory(ctx, profile, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(dir)
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "default", "Linear MCP OAuth profile (same as vcto sync --profile)")
	return cmd
}
