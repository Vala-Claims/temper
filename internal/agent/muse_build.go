package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"time"
)

// MuseBuild uses Muse's own subscription and headless runner.
type MuseBuild struct {
	bin string
	env []string
}

// MuseAllowanceWindow is one subscription meter reported by Muse.
type MuseAllowanceWindow struct {
	UsedPercent *float64 `json:"usedPercent"`
	ResetsAtMs  int64    `json:"resetsAtMs"`
}

// MuseAllowance is the version-one subscription observation, in Unix milliseconds.
type MuseAllowance struct {
	Window MuseAllowanceWindow `json:"window"`
	Weekly MuseAllowanceWindow `json:"weekly"`
	AsOfMs int64               `json:"asOfMs"`
}

var museUsageHelp = regexp.MustCompile(`(?m)^[ \t]+usage[ \t]+Show your subscription allowance`)
var museExecHelp = regexp.MustCompile(`(?m)^[ \t]+exec[ \t]+Run one prompt non-interactively`)

// ResolveMuseBuild confirms the CLI recognizes usage and exec before using them.
func ResolveMuseBuild(ctx context.Context) (MuseBuild, error) {
	bin, err := exec.LookPath("muse")
	if err != nil {
		return MuseBuild{}, fmt.Errorf("locate Muse CLI: %w", err)
	}
	b := MuseBuild{bin: bin, env: append(
		[]string{"MUSE_NO_AUTO_UPDATE=1", "MUSE_LOGIN=0", "MUSE_LAUNCHER_INSTALL=0"},
		buildEnv("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR")...,
	)}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(check, bin, "--help")
	cmd.Env = b.env
	var out buildOutput
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if cmd.Run() != nil || out.overflow || !museUsageHelp.Match(out.buf.Bytes()) || !museExecHelp.Match(out.buf.Bytes()) {
		return MuseBuild{}, fmt.Errorf("Muse CLI must support the usage and exec subcommands")
	}
	return b, nil
}

// Allowance reads subscription quota without making an inference request.
func (b MuseBuild) Allowance(ctx context.Context) (*MuseAllowance, error) {
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(check, b.bin, "usage", "--json")
	cmd.Env = b.env
	var response struct {
		Version   int            `json:"schemaVersion"`
		Allowance *MuseAllowance `json:"allowance"`
		Reason    string         `json:"reason"`
	}
	if err := readBuildJSON(cmd, "Muse usage", &response); err != nil {
		return nil, err
	}
	if response.Version != 1 {
		return nil, fmt.Errorf("unsupported Muse allowance schema")
	}
	if response.Reason != "" {
		return nil, nil
	}
	return response.Allowance, nil
}

// Execute runs a bounded headless Muse build without overriding approvals or trust.
func (b MuseBuild) Execute(ctx context.Context, workspace, model, goal string) error {
	cmd := exec.CommandContext(ctx, b.bin, "exec", "--provider", "meta", "--model", model, "--workspace", workspace, "--worktree=off", "--json", "--approval-mode", "on-request", "--sandbox-network", "restricted", "--disable-web-tools", "--disable-reminders", "--disable-request-user-input", "--no-foreign-personal-context", "--max-model-steps", "24", "--", goal)
	cmd.Dir = workspace
	cmd.Env = b.env
	cmd.WaitDelay = 5 * time.Second
	var out buildOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("Muse process did not complete: %w", err)
	}
	if out.overflow || !museCompleted(out.buf.Bytes()) {
		return fmt.Errorf("Muse did not report a verified completed run")
	}
	return nil
}

func museCompleted(data []byte) bool {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 4<<20)
	count := 0
	for scanner.Scan() {
		var event struct {
			PayloadType string `json:"payload_type"`
			Payload     struct {
				Terminal string `json:"terminal"`
			} `json:"payload"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event.PayloadType == "" {
			return false
		}
		switch event.PayloadType {
		case "run.terminal.completed":
			if event.Payload.Terminal != "completed" {
				return false
			}
			count++
		case "run.terminal.failed", "run.terminal.cancelled", "run.terminal.canceled":
			return false
		}
	}
	return scanner.Err() == nil && count == 1
}
