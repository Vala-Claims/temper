package agent

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// ClaudeBuild runs Claude Code in the foreground using its subscription login.
type ClaudeBuild struct {
	binary string
	env    []string
}

// ResolveClaudeBuild requires an existing Claude subscription login, not API credentials.
func ResolveClaudeBuild(ctx context.Context) (ClaudeBuild, error) {
	bin, err := exec.LookPath("claude")
	if err != nil {
		return ClaudeBuild{}, fmt.Errorf("locate Claude Code CLI: %w", err)
	}
	b := ClaudeBuild{binary: bin, env: buildEnv("CLAUDE_CONFIG_DIR")}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(check, b.binary, "auth", "status")
	cmd.Env = b.env
	var status struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if err := readBuildJSON(cmd, "Claude", &status); err != nil || !status.LoggedIn || status.AuthMethod != "claude.ai" {
		return ClaudeBuild{}, fmt.Errorf("Claude dispatch requires a Claude subscription login matching its Hermes quota account")
	}
	return b, nil
}

// Execute runs one Claude Code build and requires an explicit successful result.
func (b ClaudeBuild) Execute(ctx context.Context, workspace, model, goal string) error {
	const settings = `{"sandbox":{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false}}`
	cmd := exec.CommandContext(ctx, b.binary, "--print", "--output-format", "json", "--safe-mode",
		"--permission-mode", "acceptEdits", "--settings", settings, "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--tools", "Bash,Read,Edit,Write,Glob,Grep", "--model", model, "--", goal)
	cmd.Dir = workspace
	cmd.Env = b.env
	var result struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		IsError   *bool  `json:"is_error"`
		SessionID string `json:"session_id"`
	}
	if err := readBuildJSON(cmd, "Claude", &result); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if result.Type != "result" || result.Subtype != "success" || result.IsError == nil || *result.IsError || result.SessionID == "" {
		return fmt.Errorf("Claude did not report a verified completed turn")
	}
	return nil
}
