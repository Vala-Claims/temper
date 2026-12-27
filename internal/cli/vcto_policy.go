package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/vcto"
)

// recordPolicySnapshot stores the exact policy bytes just loaded into the
// ledger so `policy rollback` can restore them later. Best-effort: a
// snapshot failure warns but never blocks the loading command — dispatch
// correctness does not depend on version history.
func recordPolicySnapshot(ctx context.Context, dbPath, policyPath string, content []byte, warn io.Writer) {
	// Never create a ledger as a side effect of loading a policy: commands
	// that require an existing ledger must keep failing on a missing one.
	// The first service pass creates the ledger; later loads snapshot.
	if _, err := os.Stat(dbPath); err != nil {
		return
	}
	abs, err := filepath.Abs(policyPath)
	if err != nil {
		return
	}
	ledger, err := vcto.OpenLedger(ctx, dbPath)
	if err != nil {
		warnPolicySnapshot(warn, err)
		return
	}
	defer ledger.Close()
	if _, err := ledger.RecordPolicyVersion(ctx, abs, content); err != nil {
		warnPolicySnapshot(warn, err)
	}
}

func warnPolicySnapshot(warn io.Writer, err error) {
	if warn != nil {
		fmt.Fprintf(warn, "policy snapshot warning: %v\n", err)
	}
}

func vctoPolicyCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "policy", Short: "Inspect and roll back recorded policy versions"}
	cmd.AddCommand(vctoPolicyListCmd(), vctoPolicyRollbackCmd())
	return cmd
}

func vctoPolicyListCmd() *cobra.Command {
	var db, file string
	var asJSON bool
	cmd := &cobra.Command{Use: "list", Short: "List recorded policy versions (oldest first per file)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target := file
			if target != "" {
				abs, err := filepath.Abs(target)
				if err != nil {
					return err
				}
				target = abs
			}
			ledger, err := vcto.OpenLedger(cmd.Context(), db)
			if err != nil {
				return err
			}
			defer ledger.Close()
			versions, err := ledger.ListPolicyVersions(cmd.Context(), target)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(versions)
			}
			for _, v := range versions {
				fmt.Fprintf(out, "%s %s first=%s last=%s bytes=%d\n", v.File, v.Version,
					v.FirstSeen.Format(time.RFC3339), v.LastSeen.Format(time.RFC3339), v.Bytes)
			}
			return nil
		}}
	flags := cmd.Flags()
	flags.StringVar(&db, "db", vcto.DefaultLedgerPath, "shared dispatch reservation and pause ledger")
	flags.StringVar(&file, "file", "", "only list versions recorded for this policy file")
	flags.BoolVar(&asJSON, "json", false, "encode versions as JSON")
	return cmd
}

func vctoPolicyRollbackCmd() *cobra.Command {
	var db string
	cmd := &cobra.Command{Use: "rollback <file> <version>", Short: "Restore a recorded policy version's exact bytes to <file> (restart the service to apply)", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			abs, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			ledger, err := vcto.OpenLedger(cmd.Context(), db)
			if err != nil {
				return err
			}
			defer ledger.Close()
			content, version, err := ledger.PolicyVersionContent(cmd.Context(), abs, args[1])
			if err != nil {
				return err
			}
			if err := vcto.RestorePolicyFile(abs, content); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "restored %s to version %s; restart the service to apply\n", abs, version)
			return nil
		}}
	flags := cmd.Flags()
	flags.StringVar(&db, "db", vcto.DefaultLedgerPath, "shared dispatch reservation and pause ledger")
	return cmd
}
