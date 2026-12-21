package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

func deciderConfigure(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := root()
	var out strings.Builder
	cmd.SetArgs(append([]string{"vcto", "decider", "configure"}, args...))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

func deciderConfigJSON(t *testing.T, out string) (enabled bool, configFile string) {
	t.Helper()
	var doc struct {
		Enabled    bool   `json:"enabled"`
		URL        string `json:"url,omitempty"`
		Checkpoint string `json:"checkpoint,omitempty"`
		ConfigFile string `json:"config_file"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("configure output was not JSON: %v (%s)", err, out)
	}
	return doc.Enabled, doc.ConfigFile
}

func TestDeciderConfigure(t *testing.T) {
	// Isolate the test from any real user-level config so the no-file case
	// is hermetic and nothing writes outside the temp dir.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "xdg"))

	file := filepath.Join(t.TempDir(), "temper.yaml")
	if err := os.WriteFile(file, []byte("budget:\n  max_cost_per_task: 5.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Enable persists the entry and verifies it by re-reading.
	out, err := deciderConfigure(t, "--enable", "--url", "http://127.0.0.1:8377", "--checkpoint", "StrandsAgents/strands-decider-2B-qwen3.5-v1-2610", "--config", file)
	if err != nil {
		t.Fatalf("enable failed: %v (%s)", err, out)
	}
	enabled, target := deciderConfigJSON(t, out)
	if !enabled || target != file {
		t.Fatalf("enable did not verify: enabled=%v target=%s", enabled, target)
	}
	cfg, err := config.Load(config.Flags{Config: file})
	if err != nil {
		t.Fatal(err)
	}
	if _, deciderEnabled, resolveErr := vcto.ResolveDecider(cfg.Config); resolveErr != nil || !deciderEnabled {
		t.Fatalf("config file not persisted: %v %v", deciderEnabled, resolveErr)
	}

	// Disable removes the entry; the switch verifies the absence on read-back.
	out, err = deciderConfigure(t, "--disable", "--config", file)
	if err != nil {
		t.Fatalf("disable failed: %v (%s)", err, out)
	}
	if enabled, _ = deciderConfigJSON(t, out); enabled {
		t.Fatalf("disable reported enabled: %s", out)
	}
	cfg, err = config.Load(config.Flags{Config: file})
	if err != nil {
		t.Fatal(err)
	}
	if _, deciderEnabled, resolveErr := vcto.ResolveDecider(cfg.Config); resolveErr != nil || deciderEnabled {
		t.Fatalf("decider entry survived disable: %v %v", deciderEnabled, resolveErr)
	}

	// Flag matrix rejections.
	bad := [][]string{
		{},
		{"--enable", "--disable", "--config", file, "--url", "http://127.0.0.1:8377"},
		{"--enable", "--config", file},
	}
	for _, args := range bad {
		if _, err := deciderConfigure(t, args...); err == nil {
			t.Errorf("flag matrix accepted %v", args)
		}
	}

	// The write target must exist: there is nothing honest to persist into
	// when no configuration file has ever been created.
	if _, err := deciderConfigure(t, "--enable", "--url", "http://127.0.0.1:8377"); err == nil {
		t.Fatal("persisting without any config file succeeded with an implicit target")
	}

	fresh := filepath.Join(t.TempDir(), "fresh", "temper.yaml")
	out, err = deciderConfigure(t, "--enable", "--url", "http://127.0.0.1:8377", "--config", fresh)
	if err != nil {
		t.Fatalf("enable with new --config path failed: %v (%s)", err, out)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh config missing: %v", err)
	}
}
