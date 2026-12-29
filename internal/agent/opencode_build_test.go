package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// OpenCode resolves provider credentials from env keys and config/auth
// files under the XDG dirs; the resolver must forward both, or a spawn in
// an environment without a mounted auth.json runs credential-less.
func TestResolveOpenCodeBuildForwardsProviderKeys(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OLLAMA_API_KEY", "test-ollama-key")
	t.Setenv("ANTHROPIC_API_KEY", "test-anthropic-key")
	t.Setenv("OPENCODE_API_KEY", "test-opencode-key")
	t.Setenv("XDG_DATA_HOME", "/tmp/xdg-data")

	b, err := ResolveOpenCodeBuild(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(b.env, "\n")
	for _, want := range []string{
		"OLLAMA_API_KEY=test-ollama-key",
		"ANTHROPIC_API_KEY=test-anthropic-key",
		"OPENCODE_API_KEY=test-opencode-key",
		"XDG_DATA_HOME=/tmp/xdg-data",
		"HOME=",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("build env missing %q:\n%s", want, joined)
		}
	}
}
