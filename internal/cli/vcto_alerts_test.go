package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAlertsCLIPolicyGuards(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	policy := filepath.Join(dir, "policy.json")
	db := filepath.Join(dir, "vcto.db")
	valid := `{"repo":"demo/api","destinations":[{"kind":"slack","target":"C0123456789"}]}`
	for _, tc := range []struct{ data, want string }{
		{`{"repo":"demo/api","destinations":[{"kind":"email","target":"a@b.test"}]}`, "unsupported alert destination kind"},
		{`{"repo":"demo/api","destinations":[{"kind":"slack","target":"bad"}]}`, "invalid Slack channel ID"},
		{`{"repo":"demo/api","destinations":[{"kind":"slack","target":"C0123456789"}],"extra":1}`, "expected one alert policy"},
	} {
		if err := os.WriteFile(policy, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := vctoCmd()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(strings.Fields("alerts --repo demo/api --policy " + policy + " --db " + db))
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("want %s, got %v", tc.want, err)
		}
	}
	// A world-readable policy is refused.
	if err := os.Remove(policy); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy, []byte(valid), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := vctoCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(strings.Fields("alerts --repo demo/api --policy " + policy + " --db " + db))
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "private regular alert policy") {
		t.Fatalf("readable policy accepted: %v", err)
	}
	// A private policy for another repository is refused by the detector.
	if err := os.Remove(policy); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	cmd = vctoCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(strings.Fields("alerts --repo demo/other --policy " + policy + " --db " + db))
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "the alert policy covers demo/api") {
		t.Fatalf("mismatched policy accepted: %v", err)
	}
}
