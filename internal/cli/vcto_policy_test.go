package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func TestVCTOPolicyListRollback(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "ledger.db")
	file := filepath.Join(dir, "pr-review-policy.json")
	old := []byte(`{"repo":"demo/api","max_concurrent":2}`)
	current := []byte(`{"repo":"demo/api","max_concurrent":4}`)
	if err := os.WriteFile(file, current, 0o600); err != nil {
		t.Fatal(err)
	}
	ledger, err := vcto.OpenLedger(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.RecordPolicyVersion(context.Background(), file, old); err != nil {
		t.Fatal(err)
	}
	ledger.Close()
	recordPolicySnapshot(context.Background(), db, file, current, io.Discard)

	run := func(args ...string) string {
		t.Helper()
		cmd := vctoPolicyCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v (%s)", args, err, out.String())
		}
		return out.String()
	}
	listed := run("list", "--db", db, "--file", file)
	for _, want := range []string{vcto.PolicyVersionHash(old), vcto.PolicyVersionHash(current)} {
		if !strings.Contains(listed, want) {
			t.Fatalf("list missing %s: %s", want, listed)
		}
	}
	run("rollback", "--db", db, file, vcto.PolicyVersionHash(old)[:12])
	got, err := os.ReadFile(file)
	if err != nil || string(got) != string(old) {
		t.Fatalf("rolled back bytes: %q %v", got, err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode changed by rollback: %v %v", info, err)
	}
}
