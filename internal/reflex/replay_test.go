package reflex

import "testing"

// recordedStep is one labelled assessment from a recorded run: what the
// agent did, and whether a human would call the run stalled/looping.
// replayFixture replays each fixture through a fresh default Engine and
// reports detector precision/recall. A detector firing on a "progressing"
// fixture is a false positive; missing a "looping"/"stalled" fixture is a
// false negative. Fixtures are synthetic stand-ins for stored run events
// (see docs/REFLEX.md calibration note) — they exercise the detectors,
// they are not a substitute for a live run corpus.
type recordedStep struct {
	action string // normalized action, "" for none
	err    string // raw error text, "" for none
	eval   string // raw evaluator output, "" for none
	passed *bool  // evaluator outcome, nil for no evaluator
}

type replayFixture struct {
	name     string
	steps    []recordedStep
	want     ProgressState // Looping, Stalled, or Progressing
	detector string        // expected first reason, "" = any non-complete firing
}

func boolp(b bool) *bool { return &b }

var replayFixtures = []replayFixture{
	{
		name: "repeated same error, line numbers drift",
		steps: []recordedStep{
			{action: "shell:go test ./internal/...", err: "add_test.go:42: want 3 got 2\nFAIL 0.12s"},
			{action: "patch:add.go", err: "add_test.go:87: want 3 got 2\nFAIL 1.9s"},
			{action: "shell:go test ./internal/...", err: "add_test.go:41: want 3 got 2\nFAIL 0.4s"},
		},
		want: Looping, detector: "repeated-error",
	},
	{
		name: "same test fails but message changes",
		steps: []recordedStep{
			{action: "shell:go test ./internal/...", err: "add_test.go:42: want 3 got 2"},
			{action: "patch:add.go", err: "add_test.go:42: want 3 got 4"},
			{action: "shell:go test ./internal/...", err: "add_test.go:42: want 3 got 5"},
		},
		want: Progressing, detector: "",
	},
	{
		name: "eval failure repeats verbatim across steps",
		steps: []recordedStep{
			{action: "shell:go test ./internal/...", eval: "FAIL TestAdd (0.01s)", passed: boolp(false)},
			{action: "patch:add.go", eval: "FAIL TestAdd (0.02s)", passed: boolp(false)},
			{action: "shell:go test ./internal/...", eval: "FAIL TestAdd (0.01s)", passed: boolp(false)},
		},
		want: Stalled, detector: "test-stagnation",
	},
	{
		name: "progressing: distinct errors, distinct actions",
		steps: []recordedStep{
			{action: "read:main.go"},
			{action: "patch:main.go", err: "undefined: Foo"},
			{action: "shell:go test ./internal/...", eval: "FAIL TestAdd", passed: boolp(false)},
			{action: "patch:other.go", err: "undefined: Bar"},
		},
		want: Progressing, detector: "",
	},
}

// TestReplayFixtures is the detector calibration harness: it replays the
// labelled fixtures and fails on any false positive / false negative.
func TestReplayFixtures(t *testing.T) {
	type outcome struct{ hit, fp bool }
	byDetector := map[string]*outcome{}
	for _, f := range replayFixtures {
		if f.detector != "" {
			if _, ok := byDetector[f.detector]; !ok {
				byDetector[f.detector] = &outcome{}
			}
		}
		t.Run(f.name, func(t *testing.T) {
			e := NewEngine(2, 3, 20000, 6, true)
			var last Assessment
			for i, st := range f.steps {
				// Live order: Assess current Signals, then Observe it.
				// Assess merges engine history with the current step, so
				// Observing first would double-count every step.
				sig := Signals{Step: i + 1, EvalPassed: st.passed}
				if st.action != "" {
					sig.Actions = []string{st.action}
				}
				if st.err != "" {
					sig.Errors = []string{FingerprintError(st.err)}
				}
				if st.eval != "" {
					sig.EvalFingerprint = FingerprintError(st.eval)
				}
				last = e.Assess(sig)
				if st.action != "" {
					e.ObserveAction(st.action)
				}
				if st.err != "" {
					e.ObserveError(FingerprintError(st.err))
				}
			}
			if f.want == Progressing {
				if last.State == Looping || last.State == Stalled || last.State == Regressing {
					t.Fatalf("false positive: %s (%v) on progressing fixture", last.State, last.Reasons)
				}
				for _, r := range last.Reasons {
					if o, ok := byDetector[r]; ok {
						o.fp = true
					}
				}
				return
			}
			if last.State != f.want {
				t.Fatalf("want %s got %s (%v)", f.want, last.State, last.Reasons)
			}
			if f.detector != "" && !containsReason(last.Reasons, f.detector) {
				t.Fatalf("want detector %q in %v", f.detector, last.Reasons)
			}
			if f.detector != "" {
				byDetector[f.detector].hit = true
			}
		})
	}
	for _, d := range []string{"repeated-error", "test-stagnation", "repeated-action"} {
		if o, ok := byDetector[d]; ok {
			t.Logf("detector %s: labelled hits=%v falsePositive=%v", d, o.hit, o.fp)
		}
	}
}

func containsReason(reasons []string, want string) bool {
	for _, r := range reasons {
		if r == want {
			return true
		}
	}
	return false
}

// TestReplayFixtureCoverage guards the harness against silently losing
// its labelled cases.
func TestReplayFixtureCoverage(t *testing.T) {
	if len(replayFixtures) < 4 {
		t.Fatalf("want at least 4 labelled fixtures, got %d", len(replayFixtures))
	}
	seen := map[ProgressState]bool{}
	for _, f := range replayFixtures {
		seen[f.want] = true
	}
	for _, want := range []ProgressState{Looping, Stalled, Progressing} {
		if !seen[want] {
			t.Fatalf("no fixture labelled %s", want)
		}
	}
}
