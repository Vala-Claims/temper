package reflex

import (
	"fmt"
	"sort"
)

// OutcomeWindow is how many assessments after a recovery action must pass
// before it is scored: the first Progressing (or Complete) assessment
// within the window is success; the window expiring, or the run ending,
// is failure. A run that ends (completed/failed/cancelled) before the
// window closes is recorded as "early", not failure.
const OutcomeWindow = 3

// MinOutcomeSamples gates history-based reordering: below this many
// recorded outcomes for a reason, PreferRecovery's fixed order stands.
const MinOutcomeSamples = 5

// RecoveryOutcome records whether one applied recovery action returned
// the run to progress within OutcomeWindow assessments.
type RecoveryOutcome struct {
	Reason string `json:"reason"` // first assessment reason, e.g. "repeated-error"
	Action string `json:"action"` // ladder step applied, e.g. "critic"
	Agent  string `json:"agent"`
	Model  string `json:"model"`
	Result string `json:"result"` // "success", "failure" or "early"
	Steps  int    `json:"steps"`  // assessments observed before the verdict
}

// RecoveryStats aggregates outcomes by reason and action.
type RecoveryStats struct {
	ByReasonAction map[string]map[string]*OutcomeCell `json:"by_reason_action,omitempty"`
}

type OutcomeCell struct {
	Total   int `json:"total"`
	Success int `json:"success"`
}

// Rate returns success/total, or 0 when Total is 0.
func (c *OutcomeCell) Rate() float64 {
	if c == nil || c.Total == 0 {
		return 0
	}
	return float64(c.Success) / float64(c.Total)
}

func (s *RecoveryStats) Add(o RecoveryOutcome) {
	if o.Result == "early" {
		return
	}
	if s.ByReasonAction == nil {
		s.ByReasonAction = map[string]map[string]*OutcomeCell{}
	}
	byAction, ok := s.ByReasonAction[o.Reason]
	if !ok {
		byAction = map[string]*OutcomeCell{}
		s.ByReasonAction[o.Reason] = byAction
	}
	cell, ok := byAction[o.Action]
	if !ok {
		cell = &OutcomeCell{}
		byAction[o.Action] = cell
	}
	cell.Total++
	if o.Result == "success" {
		cell.Success++
	}
}

// Reorder returns the fixed order with actions having >= MinOutcomeSamples
// outcomes for reason moved ahead by success rate (descending), ties keep
// fixed order, plus a human-readable why. With fewer samples the fixed
// order is returned unchanged and why is "".
func (s *RecoveryStats) Reorder(reason string, fixed []string) ([]string, string) {
	if s == nil || len(fixed) == 0 {
		return fixed, ""
	}
	byAction := s.ByReasonAction[reason]
	if len(byAction) == 0 {
		return fixed, ""
	}
	type cand struct {
		action string
		rate   float64
		idx    int
	}
	var scored []cand
	for idx, a := range fixed {
		c := byAction[a]
		if c == nil || c.Total < MinOutcomeSamples {
			continue
		}
		scored = append(scored, cand{action: a, rate: c.Rate(), idx: idx})
	}
	if len(scored) == 0 {
		return fixed, ""
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].rate > scored[j].rate })
	// Fill only the slots sampled actions already occupy (in their
	// original index order), so unsampled actions keep fixed positions.
	out := make([]string, len(fixed))
	copy(out, fixed)
	slots := make([]int, 0, len(scored))
	for _, c := range scored {
		slots = append(slots, c.idx)
	}
	sort.Ints(slots)
	for rank, c := range scored {
		out[slots[rank]] = c.action
	}
	if equalOrder(out, fixed) {
		return out, ""
	}
	why := "history for " + reason + ": "
	for i, c := range scored {
		if i > 0 {
			why += ", "
		}
		why += c.action + " " + fmt.Sprint(int(c.rate*100)) + "% (" + fmt.Sprint(byAction[c.action].Success) + "/" + fmt.Sprint(byAction[c.action].Total) + ")"
	}
	return out, why
}

func equalOrder(a, b []string) bool {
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
