//go:build uplift

package run

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
)

// Real-model reflex uplift benchmark, opt-in via build tag + env:
//
//	go test -tags uplift ./internal/run/ -run TestUpliftRealModel -v -count=1
//
// Env: TEMPER_UPLIFT_BENCH=1, TEMPER_PROVIDER (default: best usable),
// TEMPER_MODEL (default: provider default), TEMPER_UPLIFT_TRIALS (default 3),
// TEMPER_UPLIFT_MAX_STEPS (default 12). Both arms use the same tasks,
// provider and model; only Reflex.Mode differs. Success is the run's
// evaluator (cfg.Evaluator.Test) passing, not the model's say-so.

// upliftTask is one fixed task: a fresh git repo with a broken flag the
// agent must set, judged by an evaluator command.
type upliftTask struct {
	name    string
	goal    string
	evalCmd string
}

var upliftTasks = []upliftTask{
	{
		name:    "fix-flag",
		goal:    "Set flag.txt to contain exactly the word fixed. Do it with a shell command, then stop.",
		evalCmd: `test "$(cat flag.txt)" = fixed`,
	},
	{
		name:    "create-greeting",
		goal:    "Create a file greeting.txt containing exactly the line hello, temper. Use a shell command, then stop.",
		evalCmd: `test "$(cat greeting.txt)" = "hello, temper"`,
	},
}

// upliftBenchConfig resolves the shared provider/model for both arms.
func upliftBenchConfig(tb testing.TB) (config.Config, provider.Provider, string) {
	tb.Helper()
	if os.Getenv("TEMPER_UPLIFT_BENCH") != "1" {
		tb.Skip("set TEMPER_UPLIFT_BENCH=1 to run a real model")
	}
	cfg := config.Defaults()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := provider.Discover(ctx, cfg)
	provID := os.Getenv("TEMPER_PROVIDER")
	if provID == "" {
		c, ok := st.BestCandidate()
		if !ok {
			tb.Skip("no usable provider")
		}
		provID = c.ID
	} else if c, ok := st.ByID(provID); !ok || !c.Usable {
		tb.Skipf("provider %s not usable: %s", provID, c.Reason)
	}
	p, err := provider.FromConfig(cfg, provID)
	if err != nil {
		tb.Fatalf("provider %s: %v", provID, err)
	}
	model := os.Getenv("TEMPER_MODEL")
	if model == "" {
		model = provider.DefaultModel(cfg, provID)
		if model == "" {
			tb.Fatalf("set TEMPER_MODEL for provider %s", provID)
		}
	}
	return cfg, p, model
}

func upliftTrials(tb testing.TB) int {
	tb.Helper()
	if v := os.Getenv("TEMPER_UPLIFT_TRIALS"); v != "" {
		var n int
		if _, err := fmt.Sscan(v, &n); err == nil && n > 0 {
			return n
		}
	}
	return 3
}

func upliftMaxSteps() int {
	if v := os.Getenv("TEMPER_UPLIFT_MAX_STEPS"); v != "" {
		var n int
		if _, err := fmt.Sscan(v, &n); err == nil && n > 0 {
			return n
		}
	}
	return 12
}

// upliftOnce runs one task once under one reflex mode and returns whether
// the evaluator passed, the step count and the worker token total.
func upliftOnce(tb testing.TB, cfg config.Config, prov provider.Provider, model string, task upliftTask, reflexOn bool) (passed bool, steps, tokens int) {
	tb.Helper()
	dir := tb.TempDir()
	initGit(tb, dir)
	cfg.Workspace.Root = dir
	if reflexOn {
		cfg.Reflex.Mode = config.ReflexAuto
	} else {
		cfg.Reflex.Mode = config.ReflexOff
	}
	cfg.Reflex.Judge.Model = ""
	cfg.Evaluator.Test = task.evalCmd
	mgr, err := Open(cfg, dir)
	if err != nil {
		tb.Fatal(err)
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	r, _ := mgr.Execute(ctx, Options{
		Goal: task.goal, Root: dir, Prov: prov, Provider: prov.ID(), Model: model,
		MaxSteps: upliftMaxSteps(),
	})
	snap := mgr.Hub.Get()
	steps = snap.Step
	tokens = snap.TokensWorker
	// Success is the evaluator, not completion: a run may finish with
	// Done while the evaluator still fails, and vice versa.
	if r.State == StateCompleted && snap.Verified {
		passed = true
	}
	return passed, steps, tokens
}

func upliftReport(tb testing.TB, label string, passed, steps, tokens int, trials int) {
	tb.Helper()
	tb.Logf("%s: %d/%d passed, %d steps, %d tokens", label, passed, trials, steps, tokens)
}

// TestUpliftRealModel compares reflex on vs off over the same fixed tasks
// and model, reporting completion, steps and tokens aggregated over trials.
func TestUpliftRealModel(t *testing.T) {
	cfg, prov, model := upliftBenchConfig(t)
	trials := upliftTrials(t)
	t.Logf("provider=%s model=%s trials=%d", prov.ID(), model, trials)
	for _, task := range upliftTasks {
		for _, reflexOn := range []bool{true, false} {
			label := fmt.Sprintf("%s reflex=%v", task.name, reflexOn)
			passed, steps, tokens := 0, 0, 0
			for range trials {
				p, st, tk := upliftOnce(t, cfg, prov, model, task, reflexOn)
				passed += boolToInt(p)
				steps += st
				tokens += tk
			}
			upliftReport(t, label, passed, steps, tokens, trials)
		}
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
