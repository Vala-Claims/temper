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

func vctoPRCommentFixCmd() *cobra.Command {
	var o vcto.PRCommentFixOptions
	var policy string
	var open bool
	cmd := &cobra.Command{
		Use:   "pr-comment-fix",
		Short: "Fix one review comment/suggestion in an isolated worker, push it and resolve the thread",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkPRPolicyLocation(o.Checkout, policy); err != nil {
				return err
			}
			info, err := os.Lstat(policy)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<10 {
				return fmt.Errorf("expected a private regular comment-fix policy (0600, up to 64 KiB)")
			}
			content, err := os.ReadFile(policy)
			if err != nil {
				return err
			}
			dec := json.NewDecoder(bytes.NewReader(content))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&o.Policy); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
				return fmt.Errorf("expected one comment-fix policy with repo, authors, branches, allow_fix, allow_resolve, model, spark_origin, verify and worker")
			}
			recordPolicySnapshot(cmd.Context(), o.DB, policy, content, cmd.ErrOrStderr())
			target, err := resolveSingleVCTORepo(cmd, o.Repo)
			if err != nil {
				return err
			}
			o.Repo = target.Repo
			ctx, cancel := context.WithTimeout(cmd.Context(), 20*time.Minute)
			defer cancel()
			if open {
				out, err := vcto.FixNextReviewComment(ctx, o)
				if err != nil {
					if out.State != "" {
						_ = json.NewEncoder(cmd.OutOrStdout()).Encode(out)
					}
					return err
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
			}
			if o.PR < 1 || o.Comment == "" {
				return fmt.Errorf("--pr and --comment are required unless --open is set")
			}
			out, err := vcto.FixReviewComment(ctx, o)
			if err != nil {
				if out.State != "" {
					_ = json.NewEncoder(cmd.OutOrStdout()).Encode(out)
				}
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&o.Repo, "repo", "", "GitHub owner/repo (defaults to the active repository)")
	flags.IntVar(&o.PR, "pr", 0, "open pull request number")
	flags.StringVar(&o.Comment, "comment", "", "exact review comment node ID to remediate")
	flags.StringVar(&o.Checkout, "checkout", "", "trusted repository checkout for worktrees and push identity")
	flags.StringVar(&o.DB, "db", vcto.DefaultLedgerPath, "existing shared VCTO ledger")
	flags.StringVar(&policy, "policy", "", "operator-owned comment-fix policy outside the checkout")
	flags.BoolVar(&o.Apply, "apply", false, "run the isolated worker, verify, push and resolve the thread")
	flags.BoolVar(&open, "open", false, "scan open PRs for the first unresolved review comment from an allowed commenter")
	for _, name := range []string{"checkout", "policy"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
