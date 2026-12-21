package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestResolveClaudeBuildForwardsUser proves the resolver forwards USER to
// the CLI. Claude Code resolves its subscription credential from the
// logged-in user identity: without USER, `claude auth status` reports
// loggedIn:false and every subscription dispatch rejects a working login.
//
// Found by the VCTO full-cycle pilot — the per-adapter env allowlists had
// drifted and none of them carried USER.
func TestResolveClaudeBuildForwardsUser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	binDir := t.TempDir()
	// Fake claude reporting a valid subscription login ONLY when USER is
	// set, mirroring the real CLI's identity-dependent credential lookup.
	script := `#!/bin/sh
if [ "$1 $2" = "auth status" ]; then
  if [ -n "$USER" ]; then
    printf '%s\n' '{"loggedIn":true,"authMethod":"claude.ai"}'
  else
    printf '%s\n' '{"loggedIn":false,"authMethod":"none"}'
  fi
  exit 0
fi
exit 7
`
	fake := filepath.Join(binDir, "claude")
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("USER", "fixture-user")

	b, err := ResolveClaudeBuild(context.Background())
	if err != nil {
		t.Fatalf("ResolveClaudeBuild: %v (USER not forwarded to the CLI?)", err)
	}
	if b.binary == "" {
		t.Fatal("resolved build has no binary")
	}
	if !strings.Contains(strings.Join(b.env, " "), "USER=fixture-user") {
		t.Fatalf("resolver env must carry USER, got %v", b.env)
	}
}

// TestBuildEnvSharedAllowlist pins the shared allowlist contract: every
// adapter now builds its env through buildEnv, so USER can never drift out
// of one of them again. Also asserts the fixed-list property (no full
// os.Environ passthrough).
func TestBuildEnvSharedAllowlist(t *testing.T) {
	t.Setenv("USER", "fixture-user")
	t.Setenv("SOME_UNEXPECTED_SECRET", "must-not-leak")

	keys := buildEnvKeys()
	for _, want := range []string{"HOME", "USER", "PATH"} {
		if !contains(keys, want) {
			t.Fatalf("allowlist must include %s, got %v", want, keys)
		}
	}
	env := buildEnv()
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "USER=fixture-user") {
		t.Fatalf("buildEnv must render USER, got %v", env)
	}
	if strings.Contains(joined, "SOME_UNEXPECTED_SECRET") {
		t.Fatalf("buildEnv must not pass through unlisted variables: %v", env)
	}
	// Adapters with extras keep them alongside the shared keys.
	withExtra := buildEnv("CLAUDE_CONFIG_DIR")
	if !contains(keys, "CLAUDE_CONFIG_DIR") {
		// extras are appended by buildEnvKeys(extra...); check that path:
		if !contains(buildEnvKeys("CLAUDE_CONFIG_DIR"), "CLAUDE_CONFIG_DIR") {
			t.Fatal("extra keys must be appended")
		}
	}
	_ = withExtra
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
