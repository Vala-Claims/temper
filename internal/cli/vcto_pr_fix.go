package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoPRFixCmd() *cobra.Command {
	var o vcto.PRFixOptions
	var policy string
	cmd := &cobra.Command{
		Use:   "pr-fix",
		Short: "Have a configured agent address change requests on trusted PRs, check the result and push it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkPRPolicyLocation(o.Checkout, policy); err != nil {
				return err
			}
			info, err := os.Lstat(policy)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<10 {
				return fmt.Errorf("expected a private regular fix policy (0600, up to 64 KiB)")
			}
			f, err := os.Open(policy)
			if err != nil {
				return err
			}
			defer f.Close()
			dec := json.NewDecoder(f)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&o.Policy); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
				return fmt.Errorf("expected one fix policy; see docs/TRIAGE_SWEEP.md")
			}
			target, err := resolveSingleVCTORepo(cmd, o.Repo)
			if err != nil {
				return err
			}
			o.Repo = target.Repo
			path, _ := cmd.Flags().GetString("config")
			loaded, err := config.Load(config.Flags{Config: path})
			if err != nil {
				return err
			}
			o.Config = loaded.Config
			reports, err := vcto.FixChangeRequests(cmd.Context(), o)
			if reports != nil {
				if encodeErr := json.NewEncoder(cmd.OutOrStdout()).Encode(reports); err == nil {
					err = encodeErr
				}
			}
			return err
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&o.Repo, "repo", "", "GitHub owner/repo (defaults to the active repository)")
	flags.IntVar(&o.PR, "pr", 0, "limit to one pull request")
	flags.StringVar(&o.Checkout, "checkout", "", "trusted repository checkout for worktrees and push identity")
	flags.StringVar(&o.DB, "db", vcto.DefaultLedgerPath, "shared VCTO ledger")
	flags.StringVar(&policy, "policy", "", "operator-owned fix policy outside the checkout")
	flags.BoolVar(&o.Apply, "apply", false, "run an agent on one eligible PR and push a verified fix")
	for _, name := range []string{"checkout", "policy"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
