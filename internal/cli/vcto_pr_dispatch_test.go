package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPRDispatchCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte(`{"repo":"demo/api","version":1,"prs":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(extra ...string) (string, error) {
		var out strings.Builder
		cmd := vctoCmd()
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SilenceUsage = true
		cmd.SetArgs(append([]string{"pr-dispatch", "--repo", "demo/api", "--state", path, "--workers", "not-used", "--checkout", dir}, extra...))
		err := cmd.Execute()
		return out.String(), err
	}
	if s, err := run(); err != nil || !strings.Contains(s, `"apply":false`) || !strings.Contains(s, `"state":"idle"`) {
		t.Fatal(s, err)
	}
	for _, args := range [][]string{{"--apply"}, {"--apply", "--policy", path}, {"--job", "unknown"}, {"--repo", "other/api"}} {
		if _, err := run(args...); err == nil {
			t.Fatal(args)
		}
	}
}

func TestPRPolicyLocation(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	policy := filepath.Join(root, "policy.json")
	if err := os.WriteFile(policy, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if checkPRPolicyLocation(root, policy) == nil || checkPRPolicyLocation(dir, policy) != nil {
		t.Fatal("policy boundary")
	}
	link := filepath.Join(dir, "policy.json")
	if err := os.Symlink(policy, link); err == nil && checkPRPolicyLocation(root, link) == nil {
		t.Fatal("accepted linked checkout policy")
	}
}
