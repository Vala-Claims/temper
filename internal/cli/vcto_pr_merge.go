package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoPRMergeCmd() *cobra.Command {
	var o vcto.PRMergeOptions
	var policy string
	var open bool
	var maxPRs int
	cmd := &cobra.Command{
		Use:   "pr-merge",
		Short: "Preview or apply one policy-gated, evidence-bound PR merge",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			info, err := os.Lstat(policy)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<10 {
				return fmt.Errorf("expected a private regular merge policy (0600, up to 64 KiB)")
			}
			content, err := os.ReadFile(policy)
			if err != nil {
				return err
			}
			dec := json.NewDecoder(bytes.NewReader(content))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&o.Policy); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
				return fmt.Errorf("expected one merge policy with repo, branches and allow_merge")
			}
			recordPolicySnapshot(cmd.Context(), o.DB, policy, content, cmd.ErrOrStderr())
			target, err := resolveSingleVCTORepo(cmd, o.Repo)
			if err != nil {
				return err
			}
			o.Repo = target.Repo
			if open {
				ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
				defer cancel()
				reports, err := vcto.GateOpenMerges(ctx, vcto.OpenMergeOptions{Repo: o.Repo, DB: o.DB, Policy: o.Policy, Bots: o.Bots, Apply: o.Apply, MaxPRs: maxPRs})
				if err != nil {
					return err
				}
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(reports)
			}
			if o.PR < 1 || o.Head == "" {
				return fmt.Errorf("--pr and --head are required unless --open is set")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()
			out, err := vcto.GateProtectedMerge(ctx, o)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&o.Repo, "repo", "", "GitHub owner/repo (defaults to the active repository)")
	flags.IntVar(&o.PR, "pr", 0, "pull request number")
	flags.StringVar(&o.Head, "head", "", "exact expected PR head SHA")
	flags.StringVar(&o.DB, "db", vcto.DefaultLedgerPath, "existing shared VCTO ledger (evidence, pauses, receipts)")
	flags.StringVar(&policy, "policy", "", "operator-owned merge policy outside any checkout")
	flags.StringSliceVar(&o.Bots, "trusted-bot", nil, "explicit GitHub bot login allowed to qualify (repeatable)")
	flags.BoolVar(&o.Apply, "apply", false, "squash-merge at the pinned head after all gates pass")
	flags.BoolVar(&open, "open", false, "scan open PRs instead of one --pr/--head (preview, or attempt at most one ready PR with --apply)")
	flags.IntVar(&maxPRs, "max-prs", 25, "maximum open PRs to scan with --open (1-100)")
	_ = cmd.MarkFlagRequired("policy")
	return cmd
}
