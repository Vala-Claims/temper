package reflex

import "testing"

func TestRecoveryStatsRateAndAdd(t *testing.T) {
	s := &RecoveryStats{}
	s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "critic", Result: "success"})
	s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "critic", Result: "failure"})
	s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "replan", Result: "early"})
	c := s.ByReasonAction["repeated-error"]["critic"]
	if c.Total != 2 || c.Success != 1 || c.Rate() != 0.5 {
		t.Fatalf("critic cell %+v", c)
	}
	if r := s.ByReasonAction["repeated-error"]["replan"].Rate(); r != 0 {
		t.Fatalf("early must not count as success: %v", r)
	}
}

func TestReorderFewSamplesKeepsFixedOrder(t *testing.T) {
	s := &RecoveryStats{}
	for i := 0; i < MinOutcomeSamples-1; i++ {
		s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "replan", Result: "success"})
	}
	fixed := []string{"critic", "replan", "switch_model"}
	if got, why := s.Reorder("repeated-error", fixed); !equalStrings(got, fixed) || why != "" {
		t.Fatalf("want fixed %v got %v", fixed, got)
	}
}

func TestReorderEnoughSamplesMovesWinnerFirst(t *testing.T) {
	s := &RecoveryStats{}
	for i := 0; i < MinOutcomeSamples; i++ {
		s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "replan", Result: "success"})
		s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "critic", Result: "failure"})
	}
	fixed := []string{"critic", "replan", "switch_model"}
	got, why := s.Reorder("repeated-error", fixed)
	if got[0] != "replan" || got[1] != "critic" || why == "" {
		t.Fatalf("want replan first with why, got %v why=%q", got, why)
	}
}

func TestReorderOtherReasonUntouched(t *testing.T) {
	s := &RecoveryStats{}
	for i := 0; i < MinOutcomeSamples; i++ {
		s.Add(RecoveryOutcome{Reason: "token-burn", Action: "replan", Result: "success"})
	}
	fixed := []string{"critic", "replan", "switch_model"}
	if got, why := s.Reorder("repeated-error", fixed); !equalStrings(got, fixed) || why != "" {
		t.Fatalf("other reason must not reorder: %v", got)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestReorderKeepsUnsampledInFixedSlots(t *testing.T) {
	s := &RecoveryStats{}
	for i := 0; i < MinOutcomeSamples; i++ {
		s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "replan", Result: "success"})
		s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "critic", Result: "failure"})
	}
	fixed := []string{"critic", "replan", "switch_model"}
	got, why := s.Reorder("repeated-error", fixed)
	if got[2] != "switch_model" || got[0] != "replan" || got[1] != "critic" || why == "" {
		t.Fatalf("unsampled must stay put, got %v why=%q", got, why)
	}
}

func TestReorderZeroPercentDoesNotLeapfrogUnsampled(t *testing.T) {
	s := &RecoveryStats{}
	for i := 0; i < MinOutcomeSamples; i++ {
		s.Add(RecoveryOutcome{Reason: "repeated-error", Action: "switch_model", Result: "failure"})
	}
	fixed := []string{"critic", "replan", "switch_model"}
	if got, why := s.Reorder("repeated-error", fixed); !equalStrings(got, fixed) || why != "" {
		t.Fatalf("single sampled action cannot move: %v why=%q", got, why)
	}
}

func TestEarlyDoesNotCountAsFailure(t *testing.T) {
	s := &RecoveryStats{}
	s.Add(RecoveryOutcome{Reason: "r", Action: "critic", Result: "early"})
	if c := s.ByReasonAction["r"]["critic"]; c != nil && c.Total != 0 {
		t.Fatalf("early counted in Total: %+v", c)
	}
}
