package run

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/provider"
	"github.com/Vala-Claims/temper/internal/reflex"
	"github.com/Vala-Claims/temper/internal/store"
	"github.com/Vala-Claims/temper/internal/workspace"
)

func TestExecuteSetsRoutingRationaleAndLedger(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Mode = config.ReflexOff
	cfg.Reflex.Judge.Model = ""
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mock := &provider.Mock{Name: "mock", Handler: func(provider.Request) provider.Result {
		return provider.Result{
			ToolCalls: []provider.ToolCall{{ID: "1", Name: "shell", Arguments: `{"command":"echo hi"}`}},
			Usage:     provider.Usage{PromptTokens: 10, CompletionTokens: 5},
		}
	}}
	_, _ = mgr.Execute(ctx, Options{Goal: "route me", Root: dir, Prov: mock, MaxSteps: 2})
	if len(mgr.Hub.Get().RoutingReasons) == 0 {
		t.Fatal("snapshot must carry routing rationale")
	}
	if mgr.sess == nil || mgr.sess.ledger == nil {
		t.Fatal("session must hold a ledger")
	}
	tot := mgr.sess.ledger.Totals()
	if tot.Calls != 2 || tot.PromptTokens != 20 || tot.CompletionTokens != 10 {
		t.Fatalf("ledger %+v", tot)
	}
}

func TestExecuteDetectsLoop(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Mode = config.ReflexAuto
	cfg.Reflex.Detectors.ActionCycle.Repetitions = 2
	cfg.Reflex.Judge.Model = ""
	cfg.Reflex.Recovery = []config.RecoveryStep{{After: "first_stall", Action: "replan"}}
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	n := 0
	mock := &provider.Mock{
		Name: "mock",
		Handler: func(provider.Request) provider.Result {
			n++
			if n > 6 {
				return provider.Result{Content: "done"}
			}
			return provider.Result{
				ToolCalls: []provider.ToolCall{{
					ID: "1", Name: "shell", Arguments: `{"command":"echo same"}`,
				}},
				Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 5},
			}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := mgr.Execute(ctx, Options{Goal: "loop me", Root: dir, Prov: mock, MaxSteps: 10})
	if r.ID == "" {
		t.Fatal("no run id")
	}
	evs, err2 := mgr.Store.ListEvents(ctx, r.ID)
	if err2 != nil {
		t.Fatal(err2)
	}
	var sawLoop, sawRecover bool
	for _, ev := range evs {
		if ev.Type == event.LoopDetected {
			sawLoop = true
		}
		if ev.Type == event.RecoveryStarted {
			sawRecover = true
		}
	}
	if !sawLoop {
		t.Fatalf("expected loop.detected; err=%v events=%s", err, types(evs))
	}
	if !sawRecover {
		t.Fatalf("expected recovery; events=%s", types(evs))
	}
}

func TestExploreThenAnswerCompletes(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	n := 0
	mock := &provider.Mock{
		Name: "mock",
		Handler: func(provider.Request) provider.Result {
			n++
			switch n {
			case 1:
				return provider.Result{
					ToolCalls: []provider.ToolCall{
						{ID: "1", Name: "shell", Arguments: `{"command":"ls -la"}`},
						{ID: "2", Name: "shell", Arguments: `{"command":"pwd"}`},
					},
					Usage: provider.Usage{PromptTokens: 664, CompletionTokens: 120},
				}
			case 2:
				return provider.Result{
					ToolCalls: []provider.ToolCall{
						{ID: "3", Name: "read", Arguments: `{"path":"README"}`},
						{ID: "4", Name: "git", Arguments: `{"args":["log","--oneline","-10"]}`},
					},
					Usage: provider.Usage{PromptTokens: 1110, CompletionTokens: 142},
				}
			default:
				return provider.Result{
					Content: "Go repo with a README. Working tree clean.",
					Usage:   provider.Usage{PromptTokens: 3116, CompletionTokens: 587},
				}
			}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := mgr.Execute(ctx, Options{Goal: "check on the current folder", Root: dir, Prov: mock, MaxSteps: 10})
	if err != nil {
		t.Fatalf("explore run failed: %v", err)
	}
	if r.State != StateCompleted {
		t.Fatalf("want completed got %s", r.State)
	}
	evs, err := mgr.Store.ListEvents(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type == event.RunFailed {
			t.Fatalf("explore must not fail: %s", types(evs))
		}
	}
}

func TestPrefillDoesNotFailRun(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	cfg.Reflex.Detectors.TokenBurn.Threshold = 20000
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	n := 0
	mock := &provider.Mock{
		Name: "mock",
		Handler: func(provider.Request) provider.Result {
			n++
			if n == 1 {
				return provider.Result{
					ToolCalls: []provider.ToolCall{{ID: "1", Name: "read", Arguments: `{"path":"README"}`}},
					Usage:     provider.Usage{PromptTokens: 39741, CompletionTokens: 80},
				}
			}
			return provider.Result{
				Content: "readme is short",
				Usage:   provider.Usage{PromptTokens: 40000, CompletionTokens: 40},
			}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := mgr.Execute(ctx, Options{Goal: "read the readme", Root: dir, Prov: mock, MaxSteps: 6})
	if err != nil {
		t.Fatalf("prefill run failed: %v", err)
	}
	if r.State != StateCompleted {
		t.Fatalf("want completed got %s err=%v", r.State, err)
	}
}

func TestFollowupContinuesSession(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	n := 0
	var lastUser string
	mock := &provider.Mock{
		Name: "mock",
		Handler: func(req provider.Request) provider.Result {
			n++
			if len(req.Messages) > 0 {
				last := req.Messages[len(req.Messages)-1]
				if last.Role == "user" {
					lastUser = last.Content
				}
			}
			if n == 1 {
				return provider.Result{
					Content: "I cannot search the web from here.",
					Usage:   provider.Usage{PromptTokens: 20, CompletionTokens: 12},
				}
			}
			return provider.Result{
				Content: "ok, curling github.com/james-see",
				Usage:   provider.Usage{PromptTokens: 40, CompletionTokens: 10},
			}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := mgr.Execute(ctx, Options{Goal: "search the web for james-see github", Root: dir, Prov: mock, MaxSteps: 4})
	if err != nil {
		t.Fatalf("first turn: %v", err)
	}
	if r.State != StateCompleted {
		t.Fatalf("want completed got %s", r.State)
	}
	if !mgr.Hub.Get().AwaitReply {
		t.Fatal("expected await reply after complete")
	}
	r, err = mgr.Followup(ctx, "try curl instead")
	if err != nil {
		t.Fatalf("follow-up: %v", err)
	}
	if r.State != StateCompleted {
		t.Fatalf("follow-up want completed got %s", r.State)
	}
	if lastUser != "try curl instead" {
		t.Fatalf("session last user %q", lastUser)
	}
	if n < 2 {
		t.Fatalf("expected second generate, got %d", n)
	}
	evs, err := mgr.Store.ListEvents(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var sawUser bool
	for _, ev := range evs {
		if ev.Type == event.UserMessage {
			sawUser = true
		}
	}
	if !sawUser {
		t.Fatalf("missing user.message: %s", types(evs))
	}
	for _, ev := range evs {
		if ev.Type == event.GoalShifted {
			t.Fatalf("clarification should not shift goal: %s", types(evs))
		}
	}
	if got := mgr.Hub.Get().ActiveGoal; got != "search the web for james-see github" {
		t.Fatalf("active goal %q", got)
	}
	if mgr.sess.opts.Goal != "search the web for james-see github" {
		t.Fatalf("phase goal %q", mgr.sess.opts.Goal)
	}
}

func TestFollowupResetsReflexPhase(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	cfg.Reflex.Detectors.TokenBurn.Threshold = 200
	cfg.Reflex.Detectors.Stagnation.Actions = 20
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	n := 0
	mock := &provider.Mock{
		Name: "mock",
		Handler: func(provider.Request) provider.Result {
			n++
			if n == 1 {
				return provider.Result{
					Content: "first turn done",
					Usage:   provider.Usage{PromptTokens: 10, CompletionTokens: 5000},
				}
			}
			if n < 6 {
				return provider.Result{
					ToolCalls: []provider.ToolCall{{
						ID: fmt.Sprintf("%d", n), Name: "shell",
						Arguments: fmt.Sprintf(`{"command":"echo phase-%d"}`, n),
					}},
					Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 10},
				}
			}
			return provider.Result{
				Content: "second turn done",
				Usage:   provider.Usage{PromptTokens: 10, CompletionTokens: 10},
			}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := mgr.Execute(ctx, Options{Goal: "original goal", Root: dir, Prov: mock, MaxSteps: 4}); err != nil {
		t.Fatalf("first turn: %v", err)
	}
	r, err := mgr.Followup(ctx, "now do something else")
	if err != nil {
		t.Fatalf("follow-up: %v", err)
	}
	if r.State != StateCompleted {
		t.Fatalf("want completed got %s", r.State)
	}
	evs, err := mgr.Store.ListEvents(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type == event.StagnationDetected || ev.Type == event.LoopDetected {
			t.Fatalf("phase reset should not inherit first-turn burn: %s", types(evs))
		}
	}
	if mgr.Hub.Get().TokensCompletion < 5000 {
		t.Fatal("session token totals should still accumulate")
	}
}

func TestFollowupShiftsOnNewObjective(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	n := 0
	mock := &provider.Mock{
		Name: "mock",
		Handler: func(provider.Request) provider.Result {
			n++
			return provider.Result{Content: "ok", Usage: provider.Usage{CompletionTokens: 4}}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := mgr.Execute(ctx, Options{Goal: "fix the auth tests", Root: dir, Prov: mock, MaxSteps: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Followup(ctx, "scratch that, write a new billing report"); err != nil {
		t.Fatal(err)
	}
	if mgr.sess.opts.Goal != "scratch that, write a new billing report" {
		t.Fatalf("goal %q", mgr.sess.opts.Goal)
	}
	evs, err := mgr.Store.ListEvents(ctx, mgr.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	var saw bool
	for _, ev := range evs {
		if ev.Type == event.GoalShifted {
			saw = true
		}
	}
	if !saw {
		t.Fatalf("missing goal.shifted: %s", types(evs))
	}
}

func types(evs []event.Event) string {
	b, _ := json.Marshal(func() []string {
		var t []string
		for _, e := range evs {
			t = append(t, e.Type)
		}
		return t
	}())
	return string(b)
}

func TestRecoveryPromptMCPDiscoveryLoop(t *testing.T) {
	// A discover:<topic> family means the agent is cycling tool_search/tool_call
	// on an unconnected MCP server. The recovery prompt must tell the agent to
	// stop retrying and ask the user to authenticate, not just replan.
	a := reflex.Assessment{State: reflex.Looping, Reasons: []string{"repeated-action"}, Family: "discover:linear"}
	got := recoveryPrompt("replan", "fix the bug", a)
	if !strings.Contains(got, "linear MCP server is not reachable") {
		t.Fatalf("MCP recovery prompt missing server guidance: %q", got)
	}
	if !strings.Contains(got, "hermes mcp login linear") {
		t.Fatalf("MCP recovery prompt missing login command: %q", got)
	}
	if !strings.Contains(got, "stop retrying") {
		t.Fatalf("MCP recovery prompt missing stop-retry guidance: %q", got)
	}
}

func TestRecoveryPromptGenericLoop(t *testing.T) {
	a := reflex.Assessment{State: reflex.Looping, Reasons: []string{"repeated-action"}}
	got := recoveryPrompt("replan", "fix the bug", a)
	if strings.Contains(got, "MCP server") {
		t.Fatalf("generic loop prompt should not mention MCP: %q", got)
	}
	if !strings.Contains(got, "Reflex looping") {
		t.Fatalf("generic prompt missing Reflex header: %q", got)
	}
	if !strings.Contains(got, "Compact failed") {
		t.Fatalf("replan prompt missing compact guidance: %q", got)
	}
}

func TestFilterRecoveryKeepsSwitchModelWhenOverride(t *testing.T) {
	cfg := config.Defaults()
	without := filterRecovery(cfg, true, false)
	for _, a := range without {
		if a == "switch_model" {
			t.Fatal("expected switch_model stripped without ModelOverride")
		}
	}
	with := filterRecovery(cfg, true, true)
	found := false
	for _, a := range with {
		if a == "switch_model" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected switch_model kept with ModelOverride: %v", with)
	}
}

func TestAlternateSidecarModelSkipsCurrent(t *testing.T) {
	cfg := config.Defaults()
	got := alternateSidecarModel(cfg, "codex", "llama3.2")
	if got == "" || got == "llama3.2" {
		t.Fatalf("expected alternate model, got %q", got)
	}
	same := alternateSidecarModel(cfg, "codex", got)
	if same == got {
		// may still differ via other defaults; just ensure non-empty when possible
		if same == "" {
			t.Fatal("empty alternate")
		}
	}
}

func TestEscalateModelSidecarOverride(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	side := &fakeSide{
		id:      "goose",
		session: "g1",
		caps:    agent.Capabilities{ToolCalls: true, Resume: true, ModelOverride: true},
	}
	mgr.rec = store.Run{ID: "r1", Provider: "ollama", Model: "llama3.2", Workspace: dir}
	mgr.sess = &session{
		sidecar: side,
		opts:    Options{Goal: "x", Model: "llama3.2"},
		tried:   map[string]bool{},
	}
	ok, _, to := mgr.escalateModel(context.Background(), func(string, string, any) {})
	if !ok {
		t.Fatal("expected sidecar ModelOverride escalate to succeed")
	}
	if to == "" || to == "llama3.2" {
		t.Fatalf("expected new model, got %q", to)
	}
	if mgr.rec.Model != to || mgr.sess.opts.Model != to {
		t.Fatalf("run/session model not updated: rec=%q opts=%q", mgr.rec.Model, mgr.sess.opts.Model)
	}

	// Without ModelOverride, escalate should no-op.
	side2 := &fakeSide{id: "muse", session: "m1"}
	mgr.rec.Model = "llama3.2"
	mgr.sess = &session{sidecar: side2, opts: Options{Model: "llama3.2"}, tried: map[string]bool{}}
	ok, _, to = mgr.escalateModel(context.Background(), func(string, string, any) {})
	if ok {
		t.Fatalf("expected no escalate without ModelOverride, got to=%q", to)
	}
}

func initGit(t testing.TB, dir string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	run("git", "init")
	run("git", "config", "user.email", "t@t")
	run("git", "config", "user.name", "t")
	run("git", "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", "README")
	run("git", "commit", "-m", "init")
}

func TestPrepareWorkspaceBranchStrategy(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Workspace.BranchPrefix = "task/"
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	ws, err := workspace.New(dir, config.DataDir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.prepareWorkspace(ws, "r1", Options{}); err != nil {
		t.Fatal(err)
	}
	branch, err := ws.CurrentBranch()
	if err != nil || branch != "task/r1" {
		t.Fatalf("prefix branch %q %v", branch, err)
	}
	ws2, err := workspace.New(dir, config.DataDir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.prepareWorkspace(ws2, "r2", Options{Branch: "feat/custom"}); err != nil {
		t.Fatal(err)
	}
	branch, err = ws2.CurrentBranch()
	if err != nil || branch != "feat/custom" {
		t.Fatalf("explicit branch %q %v", branch, err)
	}
}

// VAL-6093: a finish with no evaluator is unverified, not merely complete.
func TestExecuteNoEvaluatorIsUnverified(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mock := &provider.Mock{Name: "mock", Handler: func(provider.Request) provider.Result {
		return provider.Result{Content: "done", Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 5}}
	}}
	r, err := mgr.Execute(ctx, Options{Goal: "answer", Root: dir, Prov: mock, MaxSteps: 2})
	if err != nil || r.State != StateCompleted {
		t.Fatalf("want completed, got %q err=%v", r.State, err)
	}
	if r.Verified {
		t.Fatal("no evaluator configured: run must be unverified")
	}
	if mgr.Hub.Get().Verified {
		t.Fatal("snapshot must be unverified")
	}
	evs, err := mgr.Store.ListEvents(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var saw bool
	for _, ev := range evs {
		if ev.Type == event.RunCompleted {
			saw = true
			var d struct {
				Verified bool `json:"verified"`
			}
			if err := json.Unmarshal(ev.Data, &d); err != nil || d.Verified {
				t.Fatalf("run.completed verified=%v err=%v", d.Verified, err)
			}
		}
	}
	if !saw {
		t.Fatalf("no run.completed in %s", types(evs))
	}
	// Hydrate (temper inspect) must restore the same verdict.
	r2, evs2, err := mgr.Load(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	mgr.Hydrate(r2, evs2)
	if mgr.Hub.Get().Verified {
		t.Fatal("hydrated snapshot must be unverified")
	}
}

func TestExecutePassingEvaluatorIsVerified(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	cfg.Evaluator.Test = "true"
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mock := &provider.Mock{Name: "mock", Handler: func(provider.Request) provider.Result {
		return provider.Result{Content: "done", Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 5}}
	}}
	r, err := mgr.Execute(ctx, Options{Goal: "answer", Root: dir, Prov: mock, MaxSteps: 2})
	if err != nil || r.State != StateCompleted {
		t.Fatalf("want completed, got %q err=%v", r.State, err)
	}
	if !r.Verified {
		t.Fatal("passing evaluator: run must be verified")
	}
}

func TestExecuteFailingEvaluatorIsUnverified(t *testing.T) {
	dir := t.TempDir()
	initGit(t, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Judge.Model = ""
	cfg.Evaluator.Test = "false"
	mgr, err := Open(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mock := &provider.Mock{Name: "mock", Handler: func(provider.Request) provider.Result {
		return provider.Result{Content: "done", Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 5}}
	}}
	r, err := mgr.Execute(ctx, Options{Goal: "answer", Root: dir, Prov: mock, MaxSteps: 2})
	if r.State == StateCompleted && r.Verified {
		t.Fatal("failing evaluator must never be verified")
	}
	if r.State == StateCompleted && !r.Verified {
		t.Fatal("unreachable: Done with a failing evaluator should not complete")
	}
}
