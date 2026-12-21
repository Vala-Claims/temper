package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestVCTOTargetPrecedence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Chdir(home)
	cfg := filepath.Join(home, "custom.yaml")
	for _, tc := range []struct {
		name, yaml, repo, want string
		bad                    bool
	}{
		{name: "shipped", want: "Vala-Claims/temper"},
		{name: "config", yaml: "vcto:\n  default_repo: demo/custom\n", want: "demo/custom"},
		{name: "flag", yaml: "vcto:\n  default_repo: demo/custom\n", repo: "demo/other", want: "demo/other"},
		{name: "invalid config", yaml: "vcto:\n  default_repo: ''\n", bad: true},
		{name: "invalid flag", repo: "github.com/demo/other", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			cmd := root()
			cmd.SetOut(&out)
			args := []string{"vcto", "target"}
			if tc.yaml != "" {
				if err := os.WriteFile(cfg, []byte(tc.yaml), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--config", cfg)
			}
			if tc.repo != "" {
				args = append(args, "--repo", tc.repo)
			}
			cmd.SetArgs(args)
			err := cmd.Execute()
			if tc.bad {
				if err == nil {
					t.Fatal("expected invalid target to fail")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				Active string `json:"active_repo"`
				Mode   string `json:"mode"`
			}
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Active != tc.want || result.Mode != "observe-only" {
				t.Fatalf("unexpected target %+v", result)
			}
		})
	}
}
