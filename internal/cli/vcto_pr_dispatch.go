package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoPRDispatchCmd() *cobra.Command {
	var opts vcto.PRDispatchOptions
	var policy string
	cmd := &cobra.Command{Use: "pr-dispatch", Short: "Preview PR event jobs or launch one policy-approved worker", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if opts.Apply && policy == "" {
				return fmt.Errorf("--apply requires --policy")
			}
			if opts.Apply {
				if err := checkPRPolicyLocation(opts.Checkout, policy); err != nil {
					return err
				}
			}
			if policy != "" {
				content, err := os.ReadFile(policy)
				if err != nil {
					return err
				}
				d := json.NewDecoder(bytes.NewReader(content))
				d.DisallowUnknownFields()
				if err := d.Decode(&opts.Policy); err != nil {
					return fmt.Errorf("decode PR policy: %w", err)
				}
				if d.Decode(new(json.RawMessage)) != io.EOF || opts.Policy.Repo == "" || len(opts.Policy.Routes) == 0 {
					return fmt.Errorf("expected one PR policy with repo and routes")
				}
				recordPolicySnapshot(cmd.Context(), opts.DB, policy, content, cmd.ErrOrStderr())
			}
			resolved, err := resolveSingleVCTORepo(cmd, opts.Repo)
			if err != nil {
				return err
			}
			opts.Repo = resolved.Repo
			path, _ := cmd.Flags().GetString("config")
			cfg, err := config.Load(config.Flags{Config: path})
			if err != nil {
				return err
			}
			opts.Config = cfg.Config
			opts.Stderr = cmd.ErrOrStderr()
			timeout := 2 * time.Minute
			if opts.Apply {
				timeout = 45 * time.Minute
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			return vcto.DispatchPRJobs(ctx, opts, cmd.OutOrStdout())
		}}
	flags := cmd.Flags()
	flags.StringVar(&opts.Repo, "repo", "", "GitHub owner/repo (defaults to the active repository)")
	flags.StringVar(&opts.State, "state", "", "watch-prs checkpoint path (read only)")
	flags.StringVar(&opts.Workers, "workers", "", "worker inventory JSON")
	flags.StringVar(&opts.Checkout, "checkout", "", "local repository root for occupancy and worktrees")
	flags.StringVar(&opts.DB, "db", ".temper/vcto.db", "shared dispatch reservation and pause ledger")
	flags.StringVar(&opts.Profile, "profile", "", "Linear profile for read-only merge reconciliation")
	flags.StringVar(&opts.HermesProfile, "quota-profile", "", "Hermes profile for cached quota")
	flags.StringVar(&opts.Job, "job", "", "limit to an exact checkpoint job ID")
	flags.BoolVar(&opts.Latest, "latest", false, "preview only jobs from the last changed poll")
	flags.BoolVar(&opts.RefreshQuota, "refresh-quota", false, "best-effort bounded Hermes quota refresh before evaluating jobs")
	flags.StringVar(&policy, "policy", "", "operator-owned JSON routing and launch policy")
	flags.BoolVar(&opts.Apply, "apply", false, "launch at most one eligible job (requires an explicit policy)")
	for _, name := range []string{"state", "workers", "checkout"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

func checkPRPolicyLocation(checkout, policy string) error {
	resolve := func(path string) (string, error) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(abs)
	}
	root, err := resolve(checkout)
	if err != nil {
		return err
	}
	path, err := resolve(policy)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsLocal(rel) {
		return fmt.Errorf("PR apply policy must be outside the checkout")
	}
	return nil
}
