package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

// vctoAlertsCmd previews unattended VCTO conditions. Preview is read-only and
// sends nothing; --apply delivers one message per destination and records the
// incident state in the shared ledger.
func vctoAlertsCmd() *cobra.Command {
	var o vcto.AlertOptions
	var policy string
	cmd := &cobra.Command{
		Use:   "alerts",
		Short: "Preview unattended VCTO conditions and optionally notify a destination",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			info, err := os.Lstat(policy)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<10 {
				return fmt.Errorf("expected a private regular alert policy (0600, up to 64 KiB)")
			}
			f, err := os.Open(policy)
			if err != nil {
				return err
			}
			defer f.Close()
			dec := json.NewDecoder(f)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&o.Policy); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
				return fmt.Errorf("expected one alert policy with repo and destinations")
			}
			// The policy names the repository it covers. An explicit
			// --repo must agree with it.
			if o.Repo != "" && !strings.EqualFold(o.Repo, o.Policy.Repo) {
				return fmt.Errorf("require an enrolled repository: the alert policy covers %s, not %s", o.Policy.Repo, o.Repo)
			}
			target, err := resolveSingleVCTORepo(cmd, o.Policy.Repo)
			if err != nil {
				return err
			}
			o.Repo = target.Repo
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			defer cancel()
			report, err := vcto.DetectAlerts(ctx, o)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(report)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&o.Repo, "repo", "", "GitHub owner/repo (defaults to the active repository)")
	flags.StringVar(&o.DB, "db", vcto.DefaultLedgerPath, "existing shared VCTO ledger (incident state)")
	flags.StringVar(&o.State, "state", "", "watch-prs checkpoint path (the watcher heartbeat lives beside it)")
	flags.StringVar(&policy, "policy", "", "operator-owned alert policy outside any checkout (required)")
	flags.BoolVar(&o.Apply, "apply", false, "deliver the due alerts and record the incident state")
	return cmd
}
