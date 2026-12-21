package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestVCTOSnapshotCommand(t *testing.T) {
	fixture := filepath.Join("..", "vcto", "testdata", "factory.json")
	for _, tc := range []struct {
		name string
		args []string
		fail bool
	}{
		{"fixture", []string{"--fixture", fixture, "--as-of", "2026-11-17T21:00:00-05:00"}, false},
		{"missing flag", nil, true},
		{"missing file", []string{"--fixture", filepath.Join(t.TempDir(), "absent.json")}, true},
		{"invalid time", []string{"--fixture", fixture, "--as-of", "tomorrow"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			cmd := root()
			cmd.SetOut(&out)
			cmd.SetArgs(append([]string{"vcto", "snapshot"}, tc.args...))
			err := cmd.Execute()
			if tc.fail {
				if err == nil || out.Len() != 0 {
					t.Fatalf("expected error and no snapshot, got %v, %s", err, &out)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				SchemaVersion int    `json:"schema_version"`
				GeneratedAt   string `json:"generated_at"`
				Completed     int    `json:"completed_last_24h"`
			}
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.SchemaVersion != 1 || got.GeneratedAt != "2026-11-18T02:00:00Z" || got.Completed != 1 {
				t.Fatalf("unexpected snapshot: %+v", got)
			}
		})
	}
}
