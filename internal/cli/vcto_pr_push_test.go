package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPRPushCLI(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", dir)
	policy := filepath.Join(dir, "policy.json")
	db := filepath.Join(dir, "absent.db")
	const fields = `"repo":"demo/api","authors":["dev"],"branches":["dev/val-fix"]`
	for _, tc := range []struct{ data, extra, want string }{
		{`{` + fields + `,"allow_push":true,"allow_push":true}`, "", "expected one push policy"},
		{`{` + fields + `,"allow_push":true,"routes":[]}`, "", "expected one push policy"},
		{`{` + fields + `,"allow_push":false}`, "", "require an enrolled repository"},
		{`{` + fields + `,"allow_push":true}`, " --apply", "--branch"},
	} {
		if err := os.WriteFile(policy, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := vctoCmd()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(strings.Fields("pr-push --pr 3 --repo demo/api --checkout " + root + " --policy " + policy +
			" --db " + db + " --evidence " + filepath.Join(dir, "missing.json") + tc.extra))
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("want %s, got %v", tc.want, err)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("invalid request initialized a ledger")
	}
}
