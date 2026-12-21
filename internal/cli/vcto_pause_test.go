package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func runPause(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := root()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(append([]string{"vcto", "pause"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestPauseCommand(t *testing.T) {
	t.Setenv("USER", "pause-test")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "xdg"))
	db := filepath.Join(t.TempDir(), "vcto.db")
	until := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)

	// Preview renders the would-be write and writes nothing.
	out, err := runPause(t, "--scope", "worker", "--target", "cursor", "--until", until, "--reason", "deploy window", "--db", db)
	if err != nil || !strings.Contains(out, "preview only") || !strings.Contains(out, "deploy window") {
		t.Fatalf("preview: %v (%s)", err, out)
	}
	list, err := runPause(t, "list", "--db", db)
	if err != nil || !strings.Contains(list, "[]") {
		t.Fatalf("preview wrote a row: %v (%s)", err, list)
	}

	// --confirm writes; the read-back row lands with the operator attribution.
	out, err = runPause(t, "--scope", "worker", "--target", "cursor", "--until", until, "--reason", "deploy window", "--db", db, "--confirm")
	if err != nil || !strings.Contains(out, "\"created_by\": \"pause-test\"") {
		t.Fatalf("confirm: %v (%s)", err, out)
	}
	list, err = runPause(t, "list", "--db", db)
	if err != nil || !strings.Contains(list, "\"target\": \"cursor\"") || !strings.Contains(list, "deploy window") {
		t.Fatalf("list after confirm: %v (%s)", err, list)
	}

	// The factory takes no target; scope validation refuses the combination.
	if _, err := runPause(t, "--scope", "factory", "--target", "cursor", "--until", until, "--reason", "r", "--db", db, "--confirm"); err == nil {
		t.Fatal("factory pause accepted --target")
	}

	// Lift is preview-first too, then removes the row.
	out, err = runPause(t, "lift", "--scope", "worker", "--target", "cursor", "--db", db)
	if err != nil || !strings.Contains(out, "preview only") {
		t.Fatalf("lift preview: %v (%s)", err, out)
	}
	out, err = runPause(t, "lift", "--scope", "worker", "--target", "cursor", "--db", db, "--confirm")
	if err != nil || !strings.Contains(out, "\"removed\": true") {
		t.Fatalf("lift confirm: %v (%s)", err, out)
	}
	if _, err := runPause(t, "lift", "--scope", "worker", "--target", "cursor", "--db", db, "--confirm"); err != nil || !strings.Contains(out, "already flowing") {
		// The second lift reports honestly that nothing was removed.
		out2, _ := runPause(t, "lift", "--scope", "worker", "--target", "cursor", "--db", db, "--confirm")
		if !strings.Contains(out2, "already flowing") {
			t.Fatalf("double lift not honest: %v (%s)", err, out2)
		}
	}
}

func TestDispatchPreviewShowsPause(t *testing.T) {
	db := filepath.Join(t.TempDir(), "vcto.db")
	fixture := filepath.Join(t.TempDir(), "workers.json")
	workers := map[string]any{
		"request": map[string]any{"repo": "demo/api", "role": "build"},
		"workers": []any{map[string]any{
			"id": "cursor", "identity": "cursor", "agent": "cursor", "provider": "cursor",
			"repos": []string{"demo/api"}, "roles": []string{"build"}, "health": "ready",
			"observed_at": time.Now().UTC().Format(time.RFC3339Nano), "valid_for_seconds": 300,
			"capacity": 1,
			"quotas":   []any{map[string]any{"remaining_percent": 50, "resets_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)}},
		}},
	}
	raw, _ := json.Marshal(workers)
	if err := os.WriteFile(fixture, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	// Pause a worker through the CLI itself, then read the preview.
	runPause(t, "--scope", "worker", "--target", "cursor", "--until", time.Now().UTC().Add(time.Hour).Format(time.RFC3339), "--reason", "deploy window", "--db", db, "--confirm")

	cmd := root()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"vcto", "dispatch", "--fixture", fixture, "--db", db})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var decision vcto.DispatchDecision
	if err := json.Unmarshal(out.Bytes(), &decision); err != nil {
		t.Fatalf("preview output: %v (%s)", err, &out)
	}
	if decision.State != "queued" || len(decision.Checks) != 1 || !strings.Contains(decision.Checks[0].Reason, "paused until") {
		t.Fatalf("preview did not render the pause: %+v (%s)", decision, &out)
	}
}
