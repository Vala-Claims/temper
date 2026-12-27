package vcto

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AutomationSnapshot is the dashboard's VCTO automation rollup: recent
// verified merges from the action journal, held dispatch claims per worker,
// and active pauses. Merge-outcome blockers and comment-fix results are not
// journaled today, so they are deliberately absent rather than guessed.
type AutomationSnapshot struct {
	Merges     []AutomationMerge  `json:"merges"`
	HeldClaims []AutomationClaims `json:"held_claims"`
	Pauses     []AutomationPause  `json:"pauses"`
}

// AutomationMerge is one journaled verified merge (outcome = merge SHA).
type AutomationMerge struct {
	Repo        string    `json:"repo"`
	PR          int       `json:"pr"`
	MergeCommit string    `json:"merge_commit"`
	At          time.Time `json:"at"`
}

// AutomationClaims counts held dispatch claims for one worker.
type AutomationClaims struct {
	Worker        string `json:"worker"`
	Held          int    `json:"held"`
	OldestAgeSecs int64  `json:"oldest_age_seconds,omitempty"`
}

// AutomationPause mirrors an active ledger pause.
type AutomationPause struct {
	Scope  string    `json:"scope"`
	Target string    `json:"target"`
	Reason string    `json:"reason"`
	Until  time.Time `json:"until"`
}

// LoadAutomationSnapshot reads the automation rollup from the ledger at a
// fixed clock. Bounded: at most the 10 most recent verified merges.
func LoadAutomationSnapshot(ctx context.Context, ledger *Ledger, scope Enrollment, claims []DispatchClaim, now time.Time) (AutomationSnapshot, error) {
	out := AutomationSnapshot{Merges: []AutomationMerge{}, HeldClaims: []AutomationClaims{}, Pauses: []AutomationPause{}}
	// Merge receipts are journaled by the merge gate under its own
	// enrollment (one repo + "pr-merge"; see pr_merge_pass.go), never under
	// the caller's team enrollment. Query those gate scopes, derived from
	// this enrollment's repos — querying scope.key() read no merges.
	gateScopes, err := mergeReceiptScopes(scope)
	if err != nil {
		return out, err
	}
	if len(gateScopes) > 0 {
		ph := strings.Repeat("?,", len(gateScopes)-1) + "?"
		args := make([]any, len(gateScopes))
		for i, s := range gateScopes {
			args[i] = s
		}
		rows, err := ledger.db.QueryContext(ctx, `SELECT action_key, outcome, outcome_ns FROM action_journal
			WHERE scope IN (`+ph+`) AND action_key LIKE 'merge:%' AND outcome<>'' ORDER BY outcome_ns DESC LIMIT 10`, args...)
		if err != nil {
			return out, fmt.Errorf("read merge journal: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var key, outcome string
			var outcomeNs int64
			if err := rows.Scan(&key, &outcome, &outcomeNs); err != nil {
				return out, err
			}
			repo, pr, ok := parseMergeKey(key)
			if !ok || outcomeNs <= 0 {
				continue
			}
			out.Merges = append(out.Merges, AutomationMerge{Repo: repo, PR: pr, MergeCommit: outcome, At: time.Unix(0, outcomeNs).UTC()})
		}
		if err := rows.Err(); err != nil {
			return out, err
		}
	}
	byWorker := map[string]*AutomationClaims{}
	for _, c := range claims {
		if !c.Held {
			continue
		}
		entry := byWorker[c.Worker]
		if entry == nil {
			entry = &AutomationClaims{Worker: c.Worker}
			byWorker[c.Worker] = entry
		}
		entry.Held++
		if c.HeldSinceKnown && !c.HeldSince.IsZero() {
			if age := int64(now.Sub(c.HeldSince).Seconds()); age > entry.OldestAgeSecs {
				entry.OldestAgeSecs = age
			}
		}
	}
	for _, entry := range byWorker {
		out.HeldClaims = append(out.HeldClaims, *entry)
	}
	sort.Slice(out.HeldClaims, func(i, j int) bool { return out.HeldClaims[i].Worker < out.HeldClaims[j].Worker })
	pauses, err := ledger.ActivePauses(ctx, now)
	if err != nil {
		return out, err
	}
	for _, p := range pauses {
		out.Pauses = append(out.Pauses, AutomationPause{Scope: string(p.Scope), Target: p.Target, Reason: p.Reason, Until: p.Until})
	}
	return out, nil
}

// mergeReceiptScopes returns the journal scopes the merge gate writes merge
// receipts under: one enrollment per repo with the literal "pr-merge" team
// group (pr_merge_pass.go). LoadAutomationSnapshot's caller enrollment
// (operator team UUIDs) never matches these keys.
func mergeReceiptScopes(scope Enrollment) ([]string, error) {
	scopes := make([]string, 0, len(scope.repos))
	for _, repo := range scope.repos {
		gs, err := Enroll([]string{repo}, []string{"pr-merge"})
		if err != nil {
			return nil, fmt.Errorf("merge receipt scope for %s: %w", repo, err)
		}
		scopes = append(scopes, gs.key())
	}
	return scopes, nil
}

func parseMergeKey(key string) (string, int, bool) {
	rest, ok := strings.CutPrefix(key, "merge:")
	if !ok {
		return "", 0, false
	}
	repo, num, ok := strings.Cut(rest, "#")
	if !ok || repo == "" {
		return "", 0, false
	}
	pr := 0
	for _, r := range num {
		if r < '0' || r > '9' {
			return "", 0, false
		}
		pr = pr*10 + int(r-'0')
	}
	if pr <= 0 {
		return "", 0, false
	}
	return repo, pr, true
}
