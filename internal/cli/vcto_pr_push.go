package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoPRPushCmd() *cobra.Command {
	var o vcto.PRPushOptions
	var policy string
	cmd := &cobra.Command{
		Use:   "pr-push",
		Short: "Preview or apply a verified fast-forward PR branch update",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkPRPolicyLocation(o.Checkout, policy); err != nil {
				return err
			}
			info, err := os.Lstat(policy)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<10 {
				return fmt.Errorf("expected a private regular push policy (0600, up to 64 KiB)")
			}
			f, err := os.Open(policy)
			if err != nil {
				return err
			}
			defer f.Close()
			dec := json.NewDecoder(f)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&o.Policy); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
				return fmt.Errorf("expected one push policy with repo, authors, branches and allow_push")
			}
			target, err := resolveSingleVCTORepo(cmd, o.Repo)
			if err != nil {
				return err
			}
			o.Repo = target.Repo
			ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Minute)
			defer cancel()
			out, err := vcto.PushVerifiedFix(ctx, o)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&o.Repo, "repo", "", "GitHub owner/repo (defaults to the active repository)")
	flags.IntVar(&o.PR, "pr", 0, "open pull request number carrying the verified branch")
	flags.StringVar(&o.Checkout, "checkout", "", "trusted repository checkout for objects and push identity")
	flags.StringVar(&o.DB, "db", vcto.DefaultLedgerPath, "existing shared PR dispatch ledger")
	flags.StringVar(&o.Evidence, "evidence", "", "controller-written verification.json from a verified remediation")
	flags.StringVar(&policy, "policy", "", "operator-owned fast-forward push policy outside the checkout")
	flags.StringVar(&o.Branch, "branch", "", "target branch from the preview (required with --apply)")
	flags.StringVar(&o.ExpectedHead, "expected-head", "", "require this verified head from the evidence")
	flags.BoolVar(&o.Apply, "apply", false, "push the verified fix as one fast-forward commit (requires --branch)")
	for _, name := range []string{"checkout", "policy", "evidence"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
