package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

// vctoReviewOverrideCmd is the authorized bypass (#83): it runs the gate
// first, refuses to override a green gate (use the normal merge), refuses a
// moved head, and — only with --confirm — journals actor+pr+the gate's own
// refusal into the shared ledger BEFORE shelling gh's admin merge, then
// verifies the merge and records the outcome. Without --confirm it previews.
func vctoReviewOverrideCmd() *cobra.Command {
	var repo string
	var number int
	var head, reason, db string
	var confirm bool
	cmd := &cobra.Command{Use: "override", Short: "Authorized admin merge past a refused gate — audited", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
		defer cancel()
		head = strings.TrimSpace(head)
		if len(head) != 40 {
			return fmt.Errorf("override requires the exact 40-character head SHA")
		}
		gate, err := vcto.InspectReviewGate(ctx, repo, number, nil)
		if err != nil {
			return err
		}
		if gate.Head != head {
			return fmt.Errorf("current PR head differs from expected head; an override never follows a moved head")
		}
		if gate.Ready {
			return fmt.Errorf("the gate is green on this head — use review merge --apply, no override is needed")
		}
		refusal := strings.Join(gate.Blockers, "; ")
		if refusal == "" {
			refusal = "gate not ready; no blocker detail reported"
		}
		if !confirm {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				Gate         vcto.ReviewGate `json:"gate"`
				WouldMerge   string          `json:"would_merge"`
				WouldAudit   string          `json:"would_audit"`
				StatedReason string          `json:"stated_reason"`
			}{gate, fmt.Sprintf("gh pr merge %d --repo %s --admin --squash --match-head-commit %s", number, repo, head),
				"journal override:<repo>#<pr>@<head> with the refusal and verified outcome",
				strings.TrimSpace(reason)})
		}
		if strings.TrimSpace(reason) == "" {
			return fmt.Errorf("--reason is required with --confirm: an audited bypass states why")
		}
		owner := strings.TrimSpace(os.Getenv("USER"))
		if owner == "" {
			owner = "operator"
		}
		ledger, ledgerErr := vcto.OpenLedger(ctx, db)
		if ledgerErr != nil {
			return ledgerErr
		}
		defer ledger.Close()
		key, claimed, claimErr := ledger.BeginOverride(ctx, repo, number, head, owner)
		if claimErr != nil {
			return claimErr
		}
		if !claimed {
			return fmt.Errorf("an override for %s is already journaled this hour; inspect the ledger before retrying", key)
		}
		mergeOut, mergeErr := exec.CommandContext(ctx, "gh", "pr", "merge", fmt.Sprint(number),
			"--repo", repo, "--admin", "--squash", "--match-head-commit", head).CombinedOutput()
		if mergeErr != nil {
			outcome := fmt.Sprintf("override failed: %v: %s", mergeErr, strings.TrimSpace(string(mergeOut)))
			_, _ = ledger.FinishOverride(ctx, repo, number, head, owner, outcome)
			return fmt.Errorf("%s", outcome)
		}
		verifyOut, verifyErr := exec.CommandContext(ctx, "gh", "pr", "view", fmt.Sprint(number),
			"--repo", repo, "--json", "state,mergedAt").Output()
		merged := verifyErr == nil && strings.Contains(string(verifyOut), `"state":"MERGED"`)
		if !merged {
			outcome := fmt.Sprintf("override unverified after merge attempt: %v: %s", verifyErr, strings.TrimSpace(string(verifyOut)))
			_, _ = ledger.FinishOverride(ctx, repo, number, head, owner, outcome)
			return fmt.Errorf("%s", outcome)
		}
		outcome := fmt.Sprintf("merged by %s (reason: %s) past refused gate: %s", owner, strings.TrimSpace(reason), refusal)
		_, _ = ledger.FinishOverride(ctx, repo, number, head, owner, outcome)
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			State           string   `json:"state"`
			Audited         bool     `json:"audited"`
			GateBlockers    []string `json:"gate_blockers"`
			OverrideRefusal string   `json:"override_refusal"`
		}{"merged", true, gate.Blockers, refusal})
	}}
	cmd.Flags().StringVar(&repo, "repo", "", "GitHub owner/repo")
	cmd.Flags().IntVar(&number, "pr", 0, "pull request number")
	cmd.Flags().StringVar(&head, "head", "", "expected full PR head SHA")
	cmd.Flags().StringVar(&reason, "reason", "", "why the override is justified (recorded with the audit row)")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "bypass the gate (audited); without it this is a preview")
	cmd.Flags().StringVar(&db, "db", vcto.DefaultLedgerPath, "shared VCTO SQLite ledger for the audit row")
	_ = cmd.MarkFlagRequired("repo")
	_ = cmd.MarkFlagRequired("pr")
	_ = cmd.MarkFlagRequired("head")
	_ = cmd.MarkFlagRequired("reason")
	return cmd
}
