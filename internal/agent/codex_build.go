package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// CodexBuild is the foreground, subscription-only Codex launcher for VCTO.
type CodexBuild struct {
	binary string
	env    []string
}

// ResolveCodexBuild checks that the exact CLI process environment uses ChatGPT authentication.
func ResolveCodexBuild(ctx context.Context) (CodexBuild, error) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		return CodexBuild{}, fmt.Errorf("locate Codex CLI: %w", err)
	}
	env := buildEnv("CODEX_HOME")
	b := CodexBuild{binary: bin, env: env}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(check, b.binary, "login", "status")
	cmd.Env = b.env
	raw, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(raw)) != "Logged in using ChatGPT" {
		return CodexBuild{}, fmt.Errorf("Codex dispatch requires a ChatGPT login for the worker (use the same account as its Hermes quota entry)")
	}
	return b, nil
}

// Execute runs a single bounded Codex turn and requires a completed JSONL event.
func (b CodexBuild) Execute(ctx context.Context, workspace, model, goal string) error {
	return b.execute(ctx, workspace, model, goal)
}

func (b CodexBuild) execute(ctx context.Context, workspace, model, goal string) error {
	cmd := exec.CommandContext(ctx, b.binary, "exec", "--ignore-user-config", "--json", "--sandbox", "workspace-write", "--model", model,
		"-c", `model_provider="openai"`, "-c", `forced_login_method="chatgpt"`, "-c", `approval_policy="never"`, "-c", "sandbox_workspace_write.network_access=false", "-c", "features.codex_hooks=false", "--", "-")
	cmd.Dir = workspace
	cmd.Env = b.env
	cmd.Stdin = strings.NewReader(goal)
	cmd.WaitDelay = 5 * time.Second
	out := &codexBuildEvents{}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("Codex process did not complete: %w", err)
	}
	if out.terminal != "turn.completed" || out.invalid || len(out.pending) > 0 {
		return fmt.Errorf("Codex did not report a verified completed turn")
	}
	return nil
}

// Keep only the terminal event, never agent text, tool output, or secrets.
type codexBuildEvents struct {
	pending  []byte
	terminal string
	invalid  bool
}

func (e *codexBuildEvents) Write(p []byte) (int, error) {
	if e.invalid {
		return len(p), nil
	}
	e.pending = append(e.pending, p...)
	split := bytes.LastIndexByte(e.pending, '\n')
	if split < 0 {
		if len(e.pending) > 4<<20 {
			e.invalid = true
			e.pending = nil
		}
		return len(p), nil
	}
	s := bufio.NewScanner(bytes.NewReader(e.pending[:split+1]))
	s.Buffer(make([]byte, 4096), 4<<20)
	for s.Scan() {
		var ev struct{ Type string }
		if json.Unmarshal(s.Bytes(), &ev) != nil || ev.Type == "" {
			e.invalid = true
			break
		}
		if ev.Type == "turn.completed" || ev.Type == "turn.failed" {
			e.terminal = ev.Type
		}
	}
	if s.Err() != nil || len(e.pending)-split-1 > 4<<20 {
		e.invalid = true
	}
	e.pending = append(e.pending[:0], e.pending[split+1:]...)
	return len(p), nil
}
