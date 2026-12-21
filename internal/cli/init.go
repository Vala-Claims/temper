package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
)

// initCmd scaffolds a starter config for a fresh host and prints the resolved
// selection. It is non-interactive and TTY-free so it works in a systemd unit
// or CI step: if any config file already loaded, it is reported, not touched.
func initCmd(cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create a starter config and print the resolved selection",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			loaded, err := config.Load(config.Flags{Config: *cfgPath})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(loaded.Files) == 0 {
				path, err := writeDefaultConfig()
				if err != nil {
					return err
				}
				fmt.Fprintf(out, "wrote %s\n", path)
			}
			for _, f := range loaded.Files {
				abs, err := filepath.Abs(f)
				if err != nil {
					abs = f
				}
				fmt.Fprintln(out, abs)
			}
			agent, prov, model := config.Selected(loaded.Config)
			if prov == "" {
				ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Second)
				defer cancel()
				if c, ok := provider.Discover(ctx, loaded.Config).BestCandidate(); ok {
					prov = c.ID
				}
			}
			fmt.Fprintf(out, "agent=%s provider=%s model=%s\n", agent, prov, model)
			return nil
		},
	}
}

// writeDefaultConfig drops the built-in defaults as YAML into the first user
// config slot. os.UserConfigDir honors XDG_CONFIG_HOME, matching the slot
// order in config.userPaths.
func writeDefaultConfig() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "temper")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "temper.yaml")
	y, err := config.Defaults().YAML()
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(y), 0o600); err != nil {
		return "", err
	}
	return path, nil
}
