package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPRPublishCLI(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", dir)
	policy := filepath.Join(dir, "policy.json")
	db := filepath.Join(dir, "absent.db")
	const fields = `"repo":"demo/api","authors":["dev"],"publisher":"controller"`
	for _, tc := range []struct{ data, want string }{
		{`{` + fields + `,"allow_inline":false,"allow_inline":true}`, "expected one inline"},
		{`{` + fields + `,"allow_inline":true,"routes":[]}`, "expected one inline"},
		{`{` + fields + `,"allow_inline":false}`, "require an enrolled"},
		{`{` + fields + `,"allow_inline":true}`, "--finding and --expected-head"},
	} {
		if err := os.WriteFile(policy, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := vctoCmd()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"pr-publish", "--apply", "--checkout", root, "--policy", policy, "--repo", "demo/api", "--db", db, "--run-id", "r"})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("want %s, got %v", tc.want, err)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("invalid request initialized a ledger")
	}
}
