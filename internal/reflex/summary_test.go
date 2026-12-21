package reflex

import (
	"strings"
	"testing"
)

func TestSummarizeAttemptsEmpty(t *testing.T) {
	s := SummarizeAttempts(nil, nil, map[string]int{}, []string{"replan", "critic"}, 0)
	if !s.Empty {
		t.Fatalf("%+v", s)
	}
	if s.Render() != "" {
		t.Fatalf("empty summary must render \"\": %q", s.Render())
	}
}

func TestSummarizeAttemptsNamesFailures(t *testing.T) {
	actions := []string{"shell:cat", "shell:cat", "shell:cat", "shell:grep"}
	errors := []string{"exit 1: nope", "exit 1: nope"}
	attempts := map[string]int{"replan": 1}
	s := SummarizeAttempts(actions, errors, attempts, []string{"replan", "critic", "human"}, 2)
	if s.Empty {
		t.Fatal("expected non-empty summary")
	}
	out := s.Render()
	for _, want := range []string{"shell:cat", "exit 1: nope", "replan", "2 times in a row"} {
		if !strings.Contains(out, want) {
			t.Fatalf("render %q missing %q", out, want)
		}
	}
	if len(out) > SummaryMaxLen {
		t.Fatalf("render exceeds cap: %d", len(out))
	}
}

func TestSummarizeAttemptsCapsFamilies(t *testing.T) {
	actions := []string{"a", "b", "c", "d", "e", "f", "g"}
	s := SummarizeAttempts(actions, nil, map[string]int{}, nil, 0)
	// Deterministic frequency order: "a x1" first, ties break alphabetically.
	// Quoting happens in Render, not in the stored entries.
	if s.Families[0] != "a x1" {
		t.Fatalf("%v", s.Families)
	}
	if !strings.Contains(s.Render(), `"a x1"`) {
		t.Fatalf("render must quote families: %q", s.Render())
	}
}

func TestSummarizeAttemptsTriedInLadderOrder(t *testing.T) {
	attempts := map[string]int{"human": 1, "critic": 1}
	s := SummarizeAttempts(nil, nil, attempts, []string{"replan", "critic", "human"}, 0)
	if len(s.Tried) != 2 || s.Tried[0] != "critic" || s.Tried[1] != "human" {
		t.Fatalf("%v", s.Tried)
	}
	if !strings.Contains(s.Render(), "Recovery already tried: critic, human") {
		t.Fatalf("%q", s.Render())
	}
}

func TestSummaryRenderSkipsEmptySections(t *testing.T) {
	s := SummarizeAttempts(nil, []string{"boom"}, map[string]int{}, nil, 0)
	out := s.Render()
	if strings.Contains(out, "tried") || strings.Contains(out, "Recovery already") {
		t.Fatalf("partial summary must omit empty sections: %q", out)
	}
	if !strings.Contains(out, "boom") {
		t.Fatalf("partial summary must keep the error: %q", out)
	}
}

func TestLastGuardsUnboundedTails(t *testing.T) {
	tail := Last([]string{"a", "b", "c"}, 2)
	if len(tail) != 2 || tail[0] != "b" {
		t.Fatalf("%v", tail)
	}
	short := Last([]string{"a"}, 40)
	if len(short) != 1 {
		t.Fatalf("%v", short)
	}
}

func TestHistoriesDetached(t *testing.T) {
	e := NewEngine(2, 3, 20000, 6, false)
	e.ObserveAction("shell:cat")
	e.ObserveError("exit 1")
	acts, errs := e.Histories()
	acts[0] = "mutated"
	errs[0] = "mutated"
	acts2, _ := e.Histories()
	if acts2[0] == "mutated" {
		t.Fatal("Histories must return detached copies")
	}
}
