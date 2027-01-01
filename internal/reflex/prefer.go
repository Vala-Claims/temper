package reflex

import "strings"

// PreferRecovery returns preferred recovery actions for an assessment, ordered
// most-specific first. Empty means callers should use the default ladder order.
//
// Families / reasons map to interventions that address the failure mode instead
// of always walking replan → critic → switch_model.
func PreferRecovery(a Assessment) []string {
	if strings.HasPrefix(a.Family, "discover:") || a.Family == "discover" {
		// MCP/tool discovery loops need auth/human, not another replan.
		return []string{"human", "critic", "replan"}
	}
	if hasReason(a, "rumination") {
		return []string{"switch_model", "critic", "replan", "human"}
	}
	if hasReason(a, "repeated-error") {
		return []string{"critic", "replan", "switch_model", "human"}
	}
	if hasReason(a, "repeated-action") || hasReason(a, "repeated-cycle") {
		return []string{"replan", "critic", "switch_model", "switch_agent", "human"}
	}
	if hasReason(a, "token-burn") || hasReason(a, "cost-burn") {
		return []string{"switch_model", "replan", "critic", "human"}
	}
	if hasReason(a, "stagnation") || hasReason(a, "semantic-stagnation") {
		return []string{"replan", "rollback", "switch_model", "critic", "human"}
	}
	if hasReason(a, "repo-stagnation") {
		return []string{"replan", "rollback", "switch_model", "human"}
	}
	if hasReason(a, "test-stagnation") {
		return []string{"critic", "rollback", "replan", "human"}
	}
	if hasReason(a, "plan-without-exec") {
		return []string{"replan", "switch_model", "critic", "human"}
	}
	if hasReason(a, "edit-oscillation") {
		return []string{"rollback", "critic", "replan", "human"}
	}
	if a.State == Regressing || hasReason(a, "evaluator-regression") {
		return []string{"critic", "rollback", "replan", "human"}
	}
	return nil
}

func hasReason(a Assessment, want string) bool {
	want = strings.ToLower(want)
	for _, r := range a.Reasons {
		if strings.EqualFold(r, want) {
			return true
		}
	}
	if strings.EqualFold(a.Family, want) {
		return true
	}
	return false
}

// NextFor picks the next recovery action: preferred actions for the assessment
// first (when still in the ladder and under MaxEach), then remaining ladder steps.
// NextFor picks the next recovery action: preferred actions for the
// assessment first (when still in the ladder and under MaxEach), then
// remaining ladder steps. Stats, when non-nil, reorder the preferred list
// by recorded success rate; below MinOutcomeSamples it is a no-op.
func (l *Ladder) NextFor(a Assessment, stats *RecoveryStats) (string, bool) {
	if l == nil {
		return "", false
	}
	if l.MaxTotal > 0 && l.total >= l.MaxTotal {
		return "", false
	}
	inLadder := map[string]bool{}
	for _, s := range l.Steps {
		inLadder[s] = true
	}
	pref := PreferRecovery(a)
	if stats != nil && len(a.Reasons) > 0 {
		pref = stats.Reorder(a.Reasons[0], pref)
	}
	for _, step := range pref {
		if !inLadder[step] {
			continue
		}
		if l.Attempts[step] < l.cap(step) {
			l.stamp(step)
			return step, true
		}
	}
	return l.Next()
}
