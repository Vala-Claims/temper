package run

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
)

// loopThenFixProvider repeats one failing action until a recovery injection
// appears in the request, then fixes the flag file. It models an agent
// stuck in a loop that only a recovery nudge can break. The marker is the
// recovery prompt's re-anchor line: the bare word "Reflex" is unsafe here
// because the workspace path (leaked into the system prompt) contains the
// test name.
func loopThenFixProvider() *provider.Mock {
	return &provider.Mock{
		Name: "mock",
		Handler: func(req provider.Request) provider.Result {
			fixed := false
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "Re-anchor on goal:") {
					fixed = true
					break
				}
			}
			cmd := "echo loop > flag.txt"
			if fixed {
				cmd = "echo fixed > flag.txt"
			}
			return provider.Result{
				ToolCalls: []provider.ToolCall{{ID: "1", Name: "shell", Arguments: `{"command":"` + cmd + `"}`}},
				Usage:     provider.Usage{PromptTokens: 10, CompletionTokens: 5},
			}
		},
	}
}

// reflexUpliftOnce runs one loop-then-fix scenario, returning whether the run
// completed. Reflex on means the ladder may intervene; off means detection
// without intervention.
func reflexUpliftOnce(tb testing.TB, reflexOn bool) bool {
	tb.Helper()
	dir := tb.TempDir()
	initGit(tb, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	if reflexOn {
		cfg.Reflex.Mode = config.ReflexAuto
	} else {
		cfg.Reflex.Mode = config.ReflexOff
	}
	cfg.Reflex.Judge.Model = ""
	cfg.Evaluator.Test = `test "$(cat flag.txt)" = fixed`
	mgr, err := Open(cfg, dir)
	if err != nil {
		tb.Fatal(err)
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = mgr.Execute(ctx, Options{Goal: "fix the flag", Root: dir, Prov: loopThenFixProvider(), MaxSteps: 8})
	return err == nil
}

func reflexUplift(tb testing.TB, iters int) (on, off int) {
	tb.Helper()
	for i := 0; i < iters; i++ {
		if reflexUpliftOnce(tb, true) {
			on++
		}
		if reflexUpliftOnce(tb, false) {
			off++
		}
	}
	return on, off
}

// TestReflexPromptDelivery is a prompt-delivery / wiring test, not an
// uplift measurement: the mock only fixes the flag when a message contains
// "Re-anchor on goal:", which recoveryPrompt always emits, so reflex-on
// must complete and reflex-off must not. It proves the recovery prompt
// reaches the agent; it says nothing about a real model.
func TestReflexPromptDelivery(t *testing.T) {
	on, off := reflexUplift(t, 2)
	t.Logf("prompt delivered: reflex on %d/2 completed, off %d/2 completed", on, off)
	if on <= off {
		t.Fatalf("expected prompt delivery with reflex on (on=%d off=%d)", on, off)
	}
}

// BenchmarkReflexCompletion is the same mock wiring check at 6 iterations.
// It reports prompt-delivery rates, not ns/op, and is not uplift evidence.
func BenchmarkReflexCompletion(b *testing.B) {
	const iters = 6
	on, off := reflexUplift(b, iters)
	b.ReportMetric(float64(on)/iters, "on_completed/op")
	b.ReportMetric(float64(off)/iters, "off_completed/op")
	b.Logf("reflex on %d/%d completed, off %d/%d completed", on, iters, off, iters)
}

// summaryLoopProvider alternates two distinct failing shell approaches and
// only fixes the flag once an injected recovery prompt names BOTH of them.
// The bare re-anchor prompt carries detector reasons only, so only the
// bounded failed-attempt summary can break this loop.
func summaryLoopProvider() *provider.Mock {
	return &provider.Mock{
		Name: "mock",
		Handler: func(req provider.Request) provider.Result {
			injections := 0
			named := false
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "Re-anchor on goal:") {
					injections++
				}
				if strings.Contains(m.Content, "Failed attempts so far") &&
					strings.Contains(m.Content, "shell:echo a > flag.txt") &&
					strings.Contains(m.Content, "shell:echo b > flag.txt") {
					named = true
				}
			}
			cmd := "echo a > flag.txt"
			if injections%2 == 1 {
				cmd = "echo b > flag.txt"
			}
			if named {
				cmd = "echo fixed > flag.txt"
			}
			return provider.Result{
				ToolCalls: []provider.ToolCall{{ID: "1", Name: "shell", Arguments: `{"command":"` + cmd + `"}`}},
				Usage:     provider.Usage{PromptTokens: 10, CompletionTokens: 5},
			}
		},
	}
}

// summaryUpliftOnce runs the two-approach loop once under a reflex mode and
// reports whether the run completed.
func summaryUpliftOnce(tb testing.TB, mode string, summary bool) bool {
	tb.Helper()
	dir := tb.TempDir()
	initGit(tb, dir)
	cfg := config.Defaults()
	cfg.Workspace.Root = dir
	cfg.Reflex.Mode = mode
	cfg.Reflex.RecoverySummary = summary
	cfg.Reflex.Judge.Model = ""
	cfg.Evaluator.Test = `test "$(cat flag.txt)" = fixed`
	mgr, err := Open(cfg, dir)
	if err != nil {
		tb.Fatal(err)
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = mgr.Execute(ctx, Options{Goal: "fix the flag", Root: dir, Prov: summaryLoopProvider(), MaxSteps: 8})
	return err == nil
}

// TestRecoverySummaryUplift is the ablation for the failed-attempt summary:
// the two-approach loop only breaks when the recovery injection carries it.
// A bare re-anchor prompt and detection-only reflex both leave the agent
// looping to the step cap.
func TestRecoverySummaryUplift(t *testing.T) {
	const iters = 2
	var with, bare, off int
	for range iters {
		if summaryUpliftOnce(t, config.ReflexAuto, true) {
			with++
		}
		if summaryUpliftOnce(t, config.ReflexAuto, false) {
			bare++
		}
		if summaryUpliftOnce(t, config.ReflexOff, true) {
			off++
		}
	}
	t.Logf("summary %d/%d, bare prompt %d/%d, reflex off %d/%d", with, iters, bare, iters, off, iters)
	if with != iters {
		t.Fatalf("expected the summary to break the loop every time (got %d/%d)", with, iters)
	}
	if bare != 0 || off != 0 {
		t.Fatalf("expected no completion without the summary (bare=%d off=%d)", bare, off)
	}
}

// BenchmarkRecoverySummary reports completion rates for the summary ablation.
func BenchmarkRecoverySummary(b *testing.B) {
	const iters = 6
	var with, bare int
	for range iters {
		if summaryUpliftOnce(b, config.ReflexAuto, true) {
			with++
		}
		if summaryUpliftOnce(b, config.ReflexAuto, false) {
			bare++
		}
	}
	b.ReportMetric(float64(with)/iters, "with_summary/op")
	b.ReportMetric(float64(bare)/iters, "bare_prompt/op")
	b.Logf("summary %d/%d completed, bare prompt %d/%d completed", with, iters, bare, iters)
}
