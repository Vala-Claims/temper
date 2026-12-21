package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Meters a Cursor model can bill to, as far as Temper can know. Cursor meters
// its plan quota (visible in the Hermes cache) separately from a monthly
// add-on usage cap that cursor-agent exposes no command to read, so the add-on
// spend is unobservable to dispatch preflights.
const (
	// CursorMeterPlan is the tracked plan quota (composer-* and gpt-*).
	CursorMeterPlan = "plan"
	// CursorMeterAddOn is Cursor's untracked monthly add-on usage cap
	// (verified for the claude-* family in a pilot).
	CursorMeterAddOn = "add-on"
	// CursorMeterUnknown is every other model id: its meter is unknown and
	// never guessed to be safe.
	CursorMeterUnknown = "unknown"
)

// CursorModelMeter reports which Cursor meter a model bills to. Only
// composer-* and gpt-* ids are verified plan-quota models; claude-* is a
// verified add-on meter; anything else stays unknown.
func CursorModelMeter(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(m, "composer-") || strings.HasPrefix(m, "gpt-"):
		return CursorMeterPlan
	case strings.HasPrefix(m, "claude-"):
		return CursorMeterAddOn
	default:
		return CursorMeterUnknown
	}
}

// GateCursorModel refuses Cursor dispatch on models whose usage meter Temper
// cannot observe, unless the operator explicitly confirmed the add-on meter
// with --cursor-add-on-ok.
func GateCursorModel(model string, confirmed bool) error {
	switch CursorModelMeter(model) {
	case CursorMeterPlan:
		return nil
	case CursorMeterAddOn:
		if confirmed {
			return nil
		}
		return fmt.Errorf("cursor dispatch refused: model %q bills to Cursor's untracked $20 add-on usage cap, which cursor-agent exposes no command to read; dispatch a plan-quota model (composer-* or gpt-*) or pass --cursor-add-on-ok to accept the meter", model)
	default:
		if confirmed {
			return nil
		}
		return fmt.Errorf("cursor dispatch refused: model %q has an unknown usage meter (only composer-* and gpt-* are verified plan-quota models); dispatch a plan-quota model or pass --cursor-add-on-ok to accept the unobserved meter", model)
	}
}

// CursorBuild runs the headless Cursor CLI with its existing account login.
type CursorBuild struct {
	binary string
	env    []string
}

// ResolveCursorBuild checks that Cursor has an existing browser-backed login.
func ResolveCursorBuild(ctx context.Context) (CursorBuild, error) {
	bin, err := exec.LookPath("cursor-agent")
	if err != nil {
		return CursorBuild{}, fmt.Errorf("locate cursor-agent: %w", err)
	}
	b := CursorBuild{binary: bin, env: buildEnv("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR")}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(check, b.binary, "status", "--format", "json")
	cmd.Env = b.env
	var status struct {
		IsAuthenticated bool `json:"isAuthenticated"`
		HasAccessToken  bool `json:"hasAccessToken"`
		HasRefreshToken bool `json:"hasRefreshToken"`
	}
	if err := readBuildJSON(cmd, "Cursor", &status); err != nil || !status.IsAuthenticated || !status.HasAccessToken || !status.HasRefreshToken {
		return CursorBuild{}, fmt.Errorf("Cursor dispatch requires an existing browser login matching its Hermes quota account")
	}
	return b, nil
}

// Execute runs a single sandboxed turn and requires the CLI's explicit success result.
func (b CursorBuild) Execute(ctx context.Context, workspace, model, goal string) error {
	cmd := exec.CommandContext(ctx, b.binary, "--print", "--output-format", "json", "--sandbox", "enabled", "--workspace", workspace, "--model", model, "--", goal)
	cmd.Dir = workspace
	cmd.Env = b.env
	var result struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		IsError   *bool  `json:"is_error"`
		SessionID string `json:"session_id"`
	}
	if err := readBuildJSON(cmd, "Cursor", &result); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if result.Type != "result" || result.Subtype != "success" || result.IsError == nil || *result.IsError || result.SessionID == "" {
		return fmt.Errorf("Cursor did not report a verified completed turn")
	}
	return nil
}

func readBuildJSON(cmd *exec.Cmd, name string, dest any) error {
	var output buildOutput
	cmd.Stdout = &output
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s process did not complete: %w", name, err)
	}
	if output.overflow || json.Unmarshal(output.buf.Bytes(), dest) != nil {
		return fmt.Errorf("%s did not return one valid JSON result", name)
	}
	return nil
}

type buildOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (out *buildOutput) Write(p []byte) (int, error) {
	if !out.overflow {
		if out.buf.Len()+len(p) > 4<<20 {
			out.overflow = true
			out.buf.Reset()
		} else {
			_, _ = out.buf.Write(p)
		}
	}
	return len(p), nil
}
