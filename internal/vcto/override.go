package vcto

import (
	"context"
	"fmt"
	"time"
)

// Override journaling (#83): an authorized admin merge past a refused gate
// is recorded BEFORE it runs (the claim) and completed after verification
// (the outcome), so a mid-flight failure leaves a durable trace of who
// bypassed what and with which refusal.
const overrideJournalScope = "vcto-override"

func overrideEnrollment(repo string) Enrollment {
	e, err := Enroll([]string{repo}, []string{"override"})
	if err != nil {
		// repo is validated by the caller's flag; Enroll failure here is
		// unreachable for valid OWNER/REPO input.
		e = Enrollment{repos: []string{repo}, teams: []string{"override"}}
	}
	return e
}

// OverrideKey is the stable journal key for one override attempt.
func OverrideKey(repo string, pr int, head string) string {
	short := head
	if len(short) > 12 {
		short = short[:12]
	}
	return fmt.Sprintf("override:%s#%d@%s", repo, pr, short)
}

// BeginOverride claims the audit row for this override before anything
// bypasses a gate. Returns false when the same override was already claimed
// within the hour — never silently rewritten.
func (l *Ledger) BeginOverride(ctx context.Context, repo string, pr int, head, owner string) (string, bool, error) {
	if owner == "" {
		return "", false, fmt.Errorf("override audit requires the operator identity")
	}
	key := OverrideKey(repo, pr, head)
	ok, err := l.ClaimAction(ctx, overrideEnrollment(repo), key, owner, time.Now().Add(time.Hour))
	if err != nil {
		return key, false, fmt.Errorf("override audit claim failed: %w", err)
	}
	return key, ok, nil
}

// FinishOverride records the verified outcome (merged SHA or the failure
// text) on the audit row.
func (l *Ledger) FinishOverride(ctx context.Context, repo string, pr int, head, owner, outcome string) (bool, error) {
	if outcome == "" {
		return false, fmt.Errorf("override outcome is required")
	}
	return l.FinishAction(ctx, overrideEnrollment(repo), OverrideKey(repo, pr, head), owner, outcome)
}
