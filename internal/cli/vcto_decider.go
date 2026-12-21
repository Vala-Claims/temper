package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoDeciderCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "decider",
		Short: "Check the advisory local decision model",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(vctoDeciderStatusCmd())
	cmd.AddCommand(vctoDeciderConfigureCmd())
	return cmd
}

// vctoDeciderConfigureCmd persists or removes the decider switch. It is the
// one write surface behind the dashboard's settings toggle: enable requires
// --url, the write target follows the config precedence (--config pinned
// file, else the topmost loaded file), and the result is verified by
// re-reading before success is reported.
func vctoDeciderConfigureCmd() *cobra.Command {
	var enable, disable bool
	var url, checkpoint string
	cmd := &cobra.Command{Use: "configure", Short: "Persist or remove the vcto.decider switch", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if enable == disable {
			return fmt.Errorf("--enable or --disable is required (exactly one)")
		}
		if enable && !cmd.Flags().Changed("url") {
			return fmt.Errorf("--enable requires --url, the base URL of the strands-decider serve process")
		}
		cfgPath, err := cmd.Flags().GetString("config")
		if err != nil {
			return err
		}
		if strings.TrimSpace(cfgPath) != "" {
			abs, absErr := filepath.Abs(cfgPath)
			if absErr != nil {
				return absErr
			}
			cfgPath = abs
			if err := config.EnsureConfigFile(cfgPath); err != nil {
				return fmt.Errorf("prepare config file %s: %w", cfgPath, err)
			}
		}
		var entry *config.VCTODecider
		if enable {
			entry = &config.VCTODecider{Kind: vcto.DeciderKindStrandsHTTP, URL: url, Checkpoint: checkpoint}
		}
		loaded, loadErr := config.Load(config.Flags{Config: cfgPath})
		if loadErr != nil {
			return loadErr
		}
		target := cfgPath
		if target == "" {
			if len(loaded.Files) == 0 {
				return fmt.Errorf("persisting the decider switch requires an existing configuration file; pass --config PATH or create one first")
			}
			target = loaded.Files[len(loaded.Files)-1]
		}
		if err := config.PersistDecider(target, entry); err != nil {
			return fmt.Errorf("persist decider switch in %s: %w", target, err)
		}
		// Read-back verification: a write that cannot be read back is not a
		// completed write; the exit code never trusts the write alone.
		reread, err := config.Load(config.Flags{Config: cfgPath})
		if err != nil {
			return fmt.Errorf("read-back of %s failed: %w", target, err)
		}
		resolved, resolvedEnabled, err := vcto.ResolveDecider(reread.Config)
		if err != nil {
			return fmt.Errorf("read-back resolved an invalid decider entry: %w", err)
		}
		switch {
		case enable:
			if !resolvedEnabled || resolved.URL != url || (checkpoint != "" && resolved.Checkpoint != checkpoint) {
				return fmt.Errorf("read-back of %s does not match the requested switch (enabled=%v url=%q)", target, resolvedEnabled, resolved.URL)
			}
		default:
			if resolvedEnabled {
				return fmt.Errorf("read-back of %s still reports the decider enabled (url=%q)", target, resolved.URL)
			}
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		result := struct {
			Enabled    bool   `json:"enabled"`
			URL        string `json:"url,omitempty"`
			Checkpoint string `json:"checkpoint,omitempty"`
			ConfigFile string `json:"config_file"`
		}{Enabled: resolvedEnabled, URL: resolved.URL, Checkpoint: resolved.Checkpoint, ConfigFile: target}
		return enc.Encode(result)
	}}
	cmd.Flags().BoolVar(&enable, "enable", false, "persist the vcto.decider entry")
	cmd.Flags().BoolVar(&disable, "disable", false, "remove the vcto.decider entry")
	cmd.Flags().StringVar(&url, "url", "", "base http(s) URL of the strands-decider serve process (required with --enable)")
	cmd.Flags().StringVar(&checkpoint, "checkpoint", "", "checkpoint id recorded in config and compared against the server's health report")
	return cmd
}

// buildDeciderAdvisor resolves the --decider consultation for one preview:
// the configured decider entry plus the operator-declared candidate set.
// Repository candidates are optional; without them the advisory is
// urgency-only. An explicitly requested consultation with no configuration
// is an operator error, not a silent skip.
func buildDeciderAdvisor(cfgPath, repositories string) (*vcto.TriageAdvisor, error) {
	cfg, err := config.Load(config.Flags{Config: cfgPath})
	if err != nil {
		return nil, err
	}
	decider, enabled, err := vcto.ResolveDecider(cfg.Config)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, fmt.Errorf("--decider requires a vcto.decider configuration entry (check temper vcto decider status)")
	}
	var candidates []string
	for _, c := range strings.Split(repositories, ",") {
		if strings.TrimSpace(c) != "" {
			candidates = append(candidates, c)
		}
	}
	return vcto.NewTriageAdvisor(decider, nil, candidates)
}

func vctoDeciderStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Report whether vcto.decider is enabled and its server is healthy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			cfgPath, err := cmd.Flags().GetString("config")
			if err != nil {
				return err
			}
			cfg, err := config.Load(config.Flags{Config: cfgPath})
			if err != nil {
				return err
			}
			// Unconfigured decider is a status (disabled), not a command
			// failure; an invalid configuration entry is rejected loudly.
			health := vcto.DeciderHealth{Enabled: false, Reason: "no vcto.decider configuration"}
			decider, enabled, err := vcto.ResolveDecider(cfg.Config)
			if err != nil {
				return err
			}
			if enabled {
				health, err = vcto.ProbeDeciderHealth(ctx, decider)
				if err != nil {
					return err
				}
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(health)
		},
	}
}
