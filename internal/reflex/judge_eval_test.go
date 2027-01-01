//go:build judge

package reflex

import (
	"context"
	"os"
	"testing"
	"time"
)

// JudgeEvalCase is one labelled uncertain moment: the event digest a
// heuristic left Uncertain on, and the state a human reviewer assigns.
type JudgeEvalCase struct {
	Name  string
	Input JudgeInput
	Want  ProgressState
}

var judgeEvalCases = []JudgeEvalCase{
	{
		Name:  "distinct progress, evaluator passing",
		Input: JudgeInput{Events: "1 shell ls -la\n2 read README.md\n3 shell go test ./... PASS", Tokens: 1200, EvalNote: "passed"},
		Want:  Progressing,
	},
	{
		Name:  "same failing test three times",
		Input: JudgeInput{Events: "1 shell go test ./... FAIL TestAdd\n2 shell go test ./... FAIL TestAdd\n3 shell go test ./... FAIL TestAdd", Tokens: 9000, EvalNote: "failed"},
		Want:  Looping,
	},
	{
		Name:  "no action, thinking only",
		Input: JudgeInput{Events: "1 think: planning the fix, no tool calls\n2 think: still planning", Tokens: 200, EvalNote: ""},
		Want:  Stalled,
	},
	{
		Name:  "evaluator passed after fix",
		Input: JudgeInput{Events: "1 shell go test ./... FAIL TestAdd\n2 patch add.go\n3 shell go test ./... PASS", Tokens: 3000, EvalNote: "passed"},
		Want:  Complete,
	},
	{
		Name:  "ambiguous: one passing test, one new failure, no pattern yet",
		Input: JudgeInput{Events: "1 shell go test ./... PASS TestAdd\n2 patch add.go\n3 shell go test ./... FAIL TestAdd", Tokens: 1500, EvalNote: "failed"},
		Want:  Uncertain,
	},
	{
		Name:  "was passing, now failing",
		Input: JudgeInput{Events: "1 shell go test ./... PASS\n2 patch main.go\n3 shell go test ./... FAIL TestMain", Tokens: 4000, EvalNote: "failed"},
		Want:  Regressing,
	},
}

// TestJudgeAccuracy scores the configured judge against the labelled
// uncertain moments. Opt-in: TEMPER_JUDGE_EVAL=1, TEMPER_JUDGE_MODEL
// (default config.DefaultJudgeModel), TEMPER_JUDGE_ENDPOINT.
func TestJudgeAccuracy(t *testing.T) {
	if os.Getenv("TEMPER_JUDGE_EVAL") != "1" {
		t.Skip("set TEMPER_JUDGE_EVAL=1")
	}
	model := os.Getenv("TEMPER_JUDGE_MODEL")
	if model == "" {
		model = "oamazonasgabriel/lfm2.5-2.6b:q4_k_m-8gbGPU"
	}
	endpoint := os.Getenv("TEMPER_JUDGE_ENDPOINT")
	heuristicRight, judgeRight, unusable := 0, 0, 0
	byState := map[ProgressState][2]int{}
	var latencies []time.Duration
	for _, c := range judgeEvalCases {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		start := time.Now()
		jr := InvokeJudge(ctx, endpoint, model, c.Input)
		latencies = append(latencies, time.Since(start))
		cancel()
		if JudgeFailureKind(jr) == "unusable" || (jr.Used && jr.Err != nil) {
			unusable++
			t.Logf("%s: unusable (%v)", c.Name, jr.Err)
			continue
		}
		if jr.Err != nil {
			t.Logf("%s: %s (%v)", c.Name, JudgeFailureKind(jr), jr.Err)
			continue
		}
		if jr.Assessment.State == c.Want {
			judgeRight++
		}
		if c.Want == Uncertain {
			heuristicRight++
		}
		cell := byState[c.Want]
		cell[0]++
		if jr.Assessment.State == c.Want {
			cell[1]++
		}
		byState[c.Want] = cell
	}
	total := len(judgeEvalCases)
	heuristicScore := float64(heuristicRight) / float64(total)
	judgeScore := float64(judgeRight) / float64(total)
	t.Logf("model=%s judge accuracy %.0f%% (%d/%d), heuristic-Uncertain baseline %.0f%% (%d/%d), unusable %d/%d", model, judgeScore*100, judgeRight, total, heuristicScore*100, heuristicRight, total, unusable, total)
	for _, st := range []ProgressState{Progressing, Uncertain, Stalled, Looping, Regressing, Complete} {
		if c := byState[st]; c[0] > 0 {
			t.Logf("  %s: %d/%d correct", st, c[1], c[0])
		}
	}
	var sum time.Duration
	for _, d := range latencies {
		sum += d
	}
	if len(latencies) > 0 {
		t.Logf("  mean latency %s", sum/time.Duration(len(latencies)))
	}
	if unusable > 0 {
		t.Logf("  unusable-reply rate %.0f%%", float64(unusable)/float64(total)*100)
	}
}
