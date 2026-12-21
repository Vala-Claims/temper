package vcto

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
)

func TestCodexDispatchLaunch(t *testing.T) {
	testForegroundDispatchLaunch(t, "codex", "openai", "openai-codex", "codex", false)
}

func TestCursorDispatchLaunch(t *testing.T) {
	testForegroundDispatchLaunch(t, "cursor", "cursor", "cursor", "cursor-agent", true)
}

func TestClaudeDispatchLaunch(t *testing.T) {
	testForegroundDispatchLaunch(t, "claude-code", "anthropic", "anthropic", "claude", false)
}

func TestMuseDispatchLaunch(t *testing.T) {
	testForegroundDispatchLaunch(t, "muse", "meta", "muse", "muse", false)
}

func TestCursorDispatchAddOnModelRefused(t *testing.T) {
	testCursorDispatchAddOnModelRefused(t)
}

// foregroundFixture is the shared launch-test scaffolding: one Git checkout
// with a GitHub origin, one vendor CLI shim on PATH, one ledger, one worker
// inventory with fresh health and quota, and a launch closure.
type foregroundFixture struct {
	dir       string
	adapter   string
	provider  string
	model     string
	Ledger    *Ledger
	writeShim func(terminal string)
	launch    func(job, model string, confirm bool) (LaunchResult, error)
}

// newForegroundLaunchFixture builds one fixture. The shim asserts the exact
// fixture model, so every launch that reaches Execute must pass it. Refused
// launches never reach Execute, so they may pass any model.
func newForegroundLaunchFixture(t *testing.T, adapter, provider, quotaKey, command, model string) *foregroundFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	ctx := context.Background()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-m", "fixture")
	git("remote", "add", "origin", "git@github.com:demo/api.git")
	binDir := t.TempDir()
	shim := filepath.Join(binDir, command)
	writeShim := func(terminal string) {
		t.Helper()
		body := `#!/bin/sh
if [ "$1 $2" = 'login status' ]; then
    printf '%s\n' 'Logged in using ChatGPT'
    exit 0
fi
[ "$1" = exec ] || exit 7
printf '%s\n' 'fixture' > build-result.txt
printf '%s\n' 'fixture report' > temper-pr-report.md
printf '%s\n' '{"type":"` + terminal + `"}'
`
		if adapter == "cursor" {
			result := `{"type":"result","subtype":"success","is_error":false,"session_id":"fixture"}`
			if terminal != "turn.completed" {
				result = `{"type":"result","subtype":"error","is_error":true}`
			}
			body = `#!/bin/sh
if [ "$*" = 'status --format json' ]; then
    [ -z "$CURSOR_API_KEY" ] || exit 9
    printf '%s\n' '{"isAuthenticated":true,"hasAccessToken":true,"hasRefreshToken":true}'
    exit 0
fi
[ "$#" -eq 11 ] || exit 8
[ "$1 $2 $3 $4 $5 $6" = '--print --output-format json --sandbox enabled --workspace' ] || exit 7
[ "$7" = "$PWD" ] || exit 6
[ "$8 $9 ${10} ${11}" = '--model ` + model + ` -- fixture task' ] || exit 5
[ -z "$CURSOR_API_KEY" ] && [ -z "$CURSOR_API_ENDPOINT" ] || exit 4
printf '%s\n' 'fixture' > build-result.txt
printf '%s\n' 'fixture report' > temper-pr-report.md
printf '%s\n' '` + result + `'
`
		}
		if adapter == "claude-code" {
			result := `{"type":"result","subtype":"success","is_error":false,"session_id":"fixture"}`
			if terminal != "turn.completed" {
				result = `{"type":"result","subtype":"error_max_turns","is_error":true}`
			}
			body = `#!/bin/sh
[ -z "$ANTHROPIC_API_KEY" ] && [ -z "$ANTHROPIC_BASE_URL" ] && [ -z "$CLAUDE_CODE_OAUTH_TOKEN" ] || exit 9
if [ "$*" = 'auth status' ]; then
    printf '%s\n' '{"loggedIn":true,"authMethod":"claude.ai"}'
    exit 0
fi
[ "$#" -eq 17 ] || exit 8
[ "$1 $2 $3 $4 $5 $6 $7" = '--print --output-format json --safe-mode --permission-mode acceptEdits --settings' ] || exit 7
[ "$8" = '{"sandbox":{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false}}' ] || exit 6
[ "$9 ${10} ${11}" = '--strict-mcp-config --mcp-config {"mcpServers":{}}' ] || exit 5
[ "${12} ${13} ${14} ${15} ${16} ${17}" = '--tools Bash,Read,Edit,Write,Glob,Grep --model test-model -- fixture task' ] || exit 4
printf '%s\n' 'fixture' > build-result.txt
printf '%s\n' 'fixture report' > temper-pr-report.md
printf '%s\n' '` + result + `'
`
		}
		if adapter == "muse" {
			terminalEvent := `{"payload_type":"run.terminal.completed","payload":{"terminal":"completed"}}`
			if terminal != "turn.completed" {
				terminalEvent = `{"payload_type":"run.terminal.failed","payload":{"terminal":"failed"}}`
			}
			body = `#!/bin/sh
if [ "$1" = '--help' ]; then
    printf '\tusage\tShow your subscription allowance\n'
    printf '\texec\tRun one prompt non-interactively (headless)\n'
    exit 0
fi
if [ "$1 $2" = 'usage --json' ]; then
    now=$(date +%s)
    now_ms=$((now * 1000))
    reset_ms=$(((now + 3600) * 1000))
    printf '{"schemaVersion":1,"allowance":{"window":{"usedPercent":0,"resetsAtMs":%d},"weekly":{"usedPercent":0,"resetsAtMs":%d},"asOfMs":%d}}\n' "$reset_ms" "$reset_ms" "$now_ms"
    exit 0
fi
[ "$1" = exec ] || exit 7
[ "$#" -eq 21 ] || exit 8
[ "$1 $2 $3 $4 $5" = 'exec --provider meta --model test-model' ] || exit 6
[ "$6 $7" = "--workspace $PWD" ] || exit 5
[ "$8 $9 ${10} ${11}" = '--worktree=off --json --approval-mode on-request' ] || exit 4
[ "${12} ${13}" = '--sandbox-network restricted' ] || exit 3
[ "${14} ${15} ${16} ${17}" = '--disable-web-tools --disable-reminders --disable-request-user-input --no-foreign-personal-context' ] || exit 2
[ "${18} ${19} ${20} ${21}" = '--max-model-steps 24 -- fixture task' ] || exit 1
printf '%s\n' 'fixture' > build-result.txt
printf '%s\n' 'fixture report' > temper-pr-report.md
printf '%s\n' '` + terminalEvent + `'
`
		}
		if err := os.WriteFile(shim, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CURSOR_API_KEY", "fixture-only")
	t.Setenv("CURSOR_API_ENDPOINT", "https://fixture.invalid")
	t.Setenv("ANTHROPIC_API_KEY", "fixture-only")
	t.Setenv("ANTHROPIC_BASE_URL", "https://fixture.invalid")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "fixture-only")
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	now := time.Now().UTC().Add(-time.Second)
	input := dispatchInput{Request: DispatchRequest{Repo: "demo/api", Role: "build"}, Workers: []WorkerStatus{{ID: adapter, Identity: "worker", Agent: adapter, Provider: provider, HermesQuotaKey: quotaKey, Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready", ObservedAt: now, ValidForSeconds: 120, Capacity: 1}}}
	fixture, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot hermesQuotaSnapshot
	if err := json.Unmarshal([]byte(`{"providers":{"`+quotaKey+`":{"windows":[{"used_percent":0}]}}}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot.FetchedAt = now
	snapshot.Providers[quotaKey].Windows[0].Reset = now.Add(time.Hour)
	cfg := config.Defaults()
	launch := func(job, launchModel string, confirm bool) (LaunchResult, error) {
		return LaunchDispatch(ctx, ledger, cfg, strings.NewReader(string(fixture)), DispatchQuota{snapshot: snapshot}, dir, job, adapter, launchModel, "fixture task", confirm)
	}
	return &foregroundFixture{dir: dir, adapter: adapter, provider: provider, model: model, Ledger: ledger, writeShim: writeShim, launch: launch}
}

func testForegroundDispatchLaunch(t *testing.T, adapter, provider, quotaKey, command string, confirm bool) {
	fx := newForegroundLaunchFixture(t, adapter, provider, quotaKey, command, "test-model")
	launch := func(job string) (LaunchResult, error) {
		return fx.launch(job, fx.model, confirm)
	}
	fx.writeShim("turn.completed")
	ctx := context.Background()
	first, err := launch("success")
	if err != nil || first.State != run.StateCompleted || first.RunID == "" {
		t.Fatalf("unexpected run: %+v %v", first, err)
	}
	cfg := config.Defaults()
	mgr, err := run.Open(cfg, fx.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	stored, err := mgr.Store.GetRun(ctx, first.RunID)
	if err != nil || stored.Agent != fx.adapter || stored.Provider != fx.provider || stored.Workspace == fx.dir {
		t.Fatalf("unexpected stored run: %+v %v", stored, err)
	}
	if _, err := os.Stat(filepath.Join(stored.Workspace, "build-result.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(fx.dir, "build-result.txt")); !os.IsNotExist(err) {
		t.Fatalf("fixture edited the checkout root: %v", err)
	}
	if replay, err := launch("success"); err != nil || replay.Decision.State != "already_reserved" || replay.RunID != "" {
		t.Fatalf("unexpected replay: %+v %v", replay, err)
	}
	fx.writeShim("turn.failed")
	failed, err := launch("uncertain")
	if err == nil || failed.State != run.StateExecuting || failed.RunID == "" {
		t.Fatalf("expected unresolved run: %+v %v", failed, err)
	}
	if next, err := launch("new-job"); err != nil || next.Decision.State != "queued" || next.RunID != "" {
		t.Fatalf("uncertain run did not hold capacity: %+v %v", next, err)
	}
}

func testCursorDispatchAddOnModelRefused(t *testing.T) {
	// The shim matches the native plan model that completes the fixture job;
	// refused launches never reach Execute.
	fx := newForegroundLaunchFixture(t, "cursor", "cursor", "cursor", "cursor-agent", "gpt-5.3-codex")
	job := "addon-refused"
	refused, err := fx.launch(job, "claude-sonnet-5-thinking-high", false)
	if err == nil {
		t.Fatalf("add-on metered model launched: %+v", refused)
	}
	if !strings.Contains(err.Error(), "add-on") || !strings.Contains(err.Error(), "--cursor-add-on-ok") {
		t.Errorf("refusal does not name the meter and the confirmation flag: %v", err)
	}
	if refused.RunID != "" || refused.Decision.State != "" {
		t.Fatalf("refused launch reserved a worker: %+v", refused)
	}
	if unknown, err := fx.launch(job, "grok-4.7-high", false); err == nil {
		t.Fatalf("unknown-meter model launched: %+v", unknown)
	} else if !strings.Contains(err.Error(), "unknown usage meter") {
		t.Errorf("unknown-meter refusal does not say the meter is unknown: %v", err)
	}
	fx.writeShim("turn.completed")
	completed, err := fx.launch(job, fx.model, true)
	if err != nil || completed.State != run.StateCompleted || completed.RunID == "" {
		t.Fatalf("confirmed plan model did not complete the refused job: %+v %v", completed, err)
	}
	if replay, err := fx.launch(job, fx.model, true); err != nil || replay.Decision.State != "already_reserved" {
		t.Fatalf("unexpected replay: %+v %v", replay, err)
	}
}
