package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "vcto",
		Short: "Software factory coordination",
	}
	var fixturePath, asOf string
	snapshot := &cobra.Command{
		Use:   "snapshot",
		Short: "Print a VCTO dashboard snapshot from a local fixture (offline)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			now := time.Now()
			if cmd.Flags().Changed("as-of") {
				var err error
				now, err = time.Parse(time.RFC3339Nano, asOf)
				if err != nil {
					return fmt.Errorf("--as-of must be an RFC3339 timestamp: %w", err)
				}
			}
			f, err := os.Open(fixturePath)
			if err != nil {
				return fmt.Errorf("open fixture: %w", err)
			}
			defer f.Close()
			s, err := vcto.ReadSnapshot(f, now)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(s)
		},
	}
	snapshot.Flags().StringVar(&fixturePath, "fixture", "", "local JSON fixture path (required)")
	snapshot.Flags().StringVar(&asOf, "as-of", "", "snapshot time in RFC3339 (defaults to the current time)")
	_ = snapshot.MarkFlagRequired("fixture")
	cmd.AddCommand(snapshot, vctoSyncCmd(), vctoIssuesCmd(), vctoLinearCmd(vcto.ConnectLinearMCP), vctoTriageCmd(vcto.PreviewTriage), vctoDispatchCmd(), vctoWorkersCmd(), vctoPauseCmd(), vctoRunsCmd(), vctoAskCmd(), vctoReviewCmd(), vctoScheduleCmd(), vctoAcceptanceCmd(), vctoTargetCmd(), vctoHandoffCmd(), vctoPublishCmd(), vctoAssignCmd(), vctoConnectorsCmd(), vctoDeciderCmd(), vctoConductorCmd(), vctoServeCmd(), vctoSetupCmd())
	cmd.AddCommand(vctoAlertsCmd(), vctoWatchPRsCmd(vcto.PollPRs), vctoPRDispatchCmd(), vctoPRPublishCmd(), vctoPRPushCmd(), vctoPRCyclesCmd(), vctoPRMergeCmd(), vctoPRCommentFixCmd(), vctoPRFixCmd(), vctoPRScoreCmd(), vctoPolicyCmd())
	return cmd
}
