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

func vctoPRPublishCmd() *cobra.Command {
	var o vcto.PRPublishOptions
	var policy string
	cmd := &cobra.Command{
		Use: "pr-publish", Short: "Preview validated inline review comments or publish one approved finding", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkPRPolicyLocation(o.Checkout, policy); err != nil {
				return err
			}
			info, err := os.Lstat(policy)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<10 {
				return fmt.Errorf("expected a private regular publication policy (0600, up to 64 KiB)")
			}
			f, err := os.Open(policy)
			if err != nil {
				return err
			}
			defer f.Close()
			dec := json.NewDecoder(f)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&o.Policy); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
				return fmt.Errorf("expected one inline publication policy with repo, authors, publisher and allow_inline")
			}
			target, err := resolveSingleVCTORepo(cmd, o.Repo)
			if err != nil {
				return err
			}
			o.Repo = target.Repo
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()
			out, err := vcto.PublishPRFinding(ctx, o)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(out)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&o.Repo, "repo", "", "GitHub owner/repo (defaults to the active repository)")
	flags.StringVar(&o.Checkout, "checkout", "", "trusted GitHub repository root")
	flags.StringVar(&o.DB, "db", vcto.DefaultLedgerPath, "existing shared PR dispatch ledger")
	flags.StringVar(&o.RunID, "run-id", "", "accepted review or incremental run ID")
	flags.StringVar(&policy, "policy", "", "operator-owned inline publication policy outside checkout")
	flags.StringVar(&o.Finding, "finding", "", "one finding_id from preview")
	flags.StringVar(&o.ExpectedHead, "expected-head", "", "exact head from preview")
	flags.BoolVar(&o.Apply, "apply", false, "post one inline comment (requires --finding and --expected-head)")
	for _, name := range []string{"checkout", "policy", "run-id"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
