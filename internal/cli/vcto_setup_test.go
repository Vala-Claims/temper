package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVCTOSetupSystemctlFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	if err := os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := vctoSetupCmd()
	cmd.SetOut(&out)
	err := installSystemdUnits(cmd, "[Service]\nType=oneshot\nExecStart=/bin/true\n")
	if err == nil || !strings.Contains(err.Error(), "daemon-reload") || strings.Contains(out.String(), "timer enabled:") {
		t.Fatalf("failed reload must not report success: err=%v out=%s", err, out.String())
	}
}

func TestVCTOSetupConductorPreview(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		profile string
	}{
		{"default", nil, "default"},
		{"explicit", []string{"--profile", "work-2"}, "work-2"},
		{"empty", []string{"--profile="}, ""},
		{"invalid", []string{"--profile", "work --apply"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("XDG_CONFIG_HOME", dir)
			t.Chdir(dir)
			if err := os.WriteFile("test config.yaml", []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			cmd := root()
			cmd.SetOut(&out)
			args := []string{"vcto", "setup", "--team", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "--config", "test config.yaml", "--db", "ledger %h $HOME.db", "--repo", "example/project", "--install-systemd", "--dry-run"}
			cmd.SetArgs(append(args, tc.args...))
			err := cmd.Execute()
			if tc.profile == "" {
				if err == nil || !strings.Contains(err.Error(), "profile") {
					t.Fatalf("expected invalid profile error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, unit, ok := strings.Cut(out.String(), "[Unit]")
			if !ok || strings.Count(unit, "ExecStart=") != 1 {
				t.Fatal("expected one rendered service in dry run")
			}
			cwd, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				"Type=oneshot", "vcto conductor --triage --review --once",
				"--profile " + tc.profile + " --config",
				`--config "` + filepath.Join(cwd, "test config.yaml") + `"`,
				`--db "` + filepath.Join(cwd, "ledger %%h $$HOME.db") + `"`,
				"--repo example/project",
			} {
				if !strings.Contains(unit, want) {
					t.Errorf("missing %q in %s", want, unit)
				}
			}
			if strings.Contains(unit, "--interval") || strings.Contains(unit, "--apply") || strings.Contains(unit, "--merge-authorized") {
				t.Fatalf("timer must own scheduling and stay observe-only: %s", unit)
			}
			if _, err := os.Stat(filepath.Join(dir, ".config", "systemd")); !os.IsNotExist(err) {
				t.Fatal("dry-run touched systemd")
			}
		})
	}
}
