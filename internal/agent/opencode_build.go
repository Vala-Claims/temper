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
	return OpenCodeBuild{binary: bin, env: buildEnv()}, nil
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
