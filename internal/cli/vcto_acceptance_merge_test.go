package cli

import (
	"io"
	"strings"
	"testing"
)

func TestAcceptanceCloseMergeFlags(t *testing.T) {
	pin := " --merge-sha " + strings.Repeat("a", 40)
	apply := " --apply --expected-updated-at 2026-11-18T02:00:00Z"
	for args, want := range map[string]string{
		"--merged-pr 7":               "--merge-sha",
		pin:                           "--merged-pr",
		"--merged-pr 0" + pin:         "positive",
		"--merged-pr 7" + pin + apply: "--authorize-merged-close",
		"--merged-pr 7" + pin + " --authorize-merged-close":         "--apply",
		"--merged-pr 7" + pin + " --authorize-merged-close --apply": "--expected-updated-at",
	} {
		cmd := vctoAcceptanceCloseCmd()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(strings.Fields("DEMO-42 --bundle example --repo demo/api --linear-team team --owner owner " + args))
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %s, got %v", args, want, err)
		}
	}
}
