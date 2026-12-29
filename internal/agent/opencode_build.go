package agent

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// OpenCodeBuild runs one non-interactive OpenCode turn.
type OpenCodeBuild struct {
	binary string
	env    []string
}

// ResolveOpenCodeBuild locates the opencode CLI.
func ResolveOpenCodeBuild(ctx context.Context) (OpenCodeBuild, error) {
	bin, err := exec.LookPath("opencode")
	if err != nil {
		return OpenCodeBuild{}, fmt.Errorf("locate opencode CLI: %w", err)
	}
	// OpenCode resolves provider credentials from its env keys (e.g.
	// OLLAMA_API_KEY activates ollama-cloud) and its config/auth files
	// under the XDG dirs, so forward both — the bare allowlist would
	// spawn it credential-less (401s) anywhere auth.json is not mounted.
	env := buildEnv("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
		"OPENCODE_API_KEY", "OLLAMA_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY")
	return OpenCodeBuild{binary: bin, env: env}, nil
}

// Execute runs `opencode run` in the worktree. A zero exit and some stdout
// are the completion signal this CLI gives in print mode.
func (b OpenCodeBuild) Execute(ctx context.Context, workspace, model, goal string) error {
	cmd := exec.CommandContext(ctx, b.binary, "run", "--format", "json", "--auto", "--model", model, goal)
	cmd.Dir = workspace
	cmd.Env = b.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("opencode process did not complete: %w", err)
	}
	if strings.TrimSpace(string(out)) == "" {
		return fmt.Errorf("opencode did not report a completed run")
	}
	return nil
}
