package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPRMergeCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	policy := filepath.Join(dir, "policy.json")
	db := filepath.Join(dir, "absent.db")
	const fields = `"repo":"demo/api","branches":["main"]`
	for _, tc := range []struct{ data, want string }{
		{`{` + fields + `,"allow_merge":true,"allow_merge":true}`, "expected one merge policy"},
		{`{` + fields + `,"allow_merge":true,"squash":true}`, "expected one merge policy"},
		{`{` + fields + `,"allow_merge":false}`, "allow_merge"},
		{`{"repo":"demo/api","allow_merge":true}`, "allow_merge"},
	} {
		if err := os.WriteFile(policy, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := vctoCmd()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(strings.Fields("pr-merge --repo demo/api --pr 3 --head " + strings.Repeat("a", 40) +
			" --policy " + policy + " --db " + db))
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("want %s, got %v", tc.want, err)
		}
	}
	if err := os.WriteFile(policy, []byte(`{`+fields+`,"allow_merge":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := vctoCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	// No ledger at the given path: the gate must fail without creating one.
	cmd.SetArgs(strings.Fields("pr-merge --repo demo/api --pr 3 --head " + strings.Repeat("a", 40) +
		" --policy " + policy + " --db " + db))
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "publication requires the existing private") {
		t.Fatalf("missing ledger accepted: %v", err)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("invalid request initialized a ledger")
	}
}
