package cli

import (
	"strings"
	"testing"
)

func TestConductorJSONRequiresOnce(t *testing.T) {
	cmd := vctoConductorCmd()
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs([]string{"--json"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--json requires --once") {
		t.Fatalf("expected single-pass guard before opening connectors, got %v", err)
	}
}
