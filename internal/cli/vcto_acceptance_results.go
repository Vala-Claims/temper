package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

// vctoAcceptanceResultsCmd normalizes a test-runner report (Playwright JSON
// reporter, or Temper-native) into the per-criterion results consumed by
// `temper vcto acceptance assemble`.
func vctoAcceptanceResultsCmd() *cobra.Command {
	var path, evidence string
	cmd := &cobra.Command{
		Use:   "results",
		Short: "Normalize a test-runner report into per-criterion acceptance results",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			got, err := vcto.ParseAcceptanceResults(path)
			if err != nil {
				return err
			}
			if evidence != "" {
				// --evidence is a base URL; each passing criterion gets
				// <base>/<criterion> so per-criterion links stay unique.
				base := strings.TrimRight(evidence, "/")
				for i := range got.Results {
					if got.Results[i].Evidence == "" && got.Results[i].Status == "pass" {
						got.Results[i].Evidence = base + "/" + got.Results[i].Criterion
					}
				}
				got.Evidence = base
			}
			for _, r := range got.Results {
				if r.Status == "pass" && r.Evidence == "" {
					return fmt.Errorf("passing criterion %q has no evidence URL; supply --evidence BASE_URL or include per-criterion evidence in the report", r.Criterion)
				}
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(got)
		},
	}
	cmd.Flags().StringVar(&path, "report", "", "test-runner report file (Playwright JSON or Temper-native results) (required)")
	cmd.Flags().StringVar(&evidence, "evidence", "", "HTTPS base URL applied to passing criteria that lack per-criterion evidence")
	_ = cmd.MarkFlagRequired("report")
	return cmd
}
