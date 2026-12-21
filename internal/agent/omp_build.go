package agent

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// OMPBuild runs one non-interactive OMP turn.
type OMPBuild struct {
	binary string
	env    []string
}

// ResolveOMPBuild locates the omp CLI.
func ResolveOMPBuild(ctx context.Context) (OMPBuild, error) {
	bin, err := exec.LookPath("omp")
	if err != nil {
		return OMPBuild{}, fmt.Errorf("locate omp CLI: %w", err)
	}
	return OMPBuild{binary: bin, env: buildEnv()}, nil
}

// Execute runs `omp --print`. A zero exit and some stdout are the completion
// signal this CLI gives in print mode.
func (b OMPBuild) Execute(ctx context.Context, workspace, model, goal string) error {
	cmd := exec.CommandContext(ctx, b.binary, "--print", "--mode", "json", "--model", model, "--cwd", workspace, goal)
	cmd.Dir = workspace
	cmd.Env = b.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("omp process did not complete: %w", err)
	}
	if strings.TrimSpace(string(out)) == "" {
		return fmt.Errorf("omp did not report a completed run")
	}
	return nil
}
