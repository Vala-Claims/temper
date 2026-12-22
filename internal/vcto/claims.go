package vcto

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// DispatchClaim is one durable reservation row as the work panel reads it.
// Held claims (empty outcome) consume worker capacity; finished claims
// remain for deduplication. HeldSince is unknown for claims written before
// the ledger recorded creation timestamps — zero, never a guess.
type DispatchClaim struct {
	Repo           string    `json:"repo"`
	Role           string    `json:"role"`
	Job            string    `json:"job"`
	Worker         string    `json:"worker"`
	Held           bool      `json:"held"`
	Outcome        string    `json:"outcome,omitempty"`
	LeaseUntil     time.Time `json:"lease_until"`
	HeldSince      time.Time `json:"held_since,omitempty"`
	HeldSinceKnown bool      `json:"held_since_known"`
	// FinishedAt is when the outcome was recorded. Zero when the row was
	// written before the ledger tracked outcome times — unknown, never a
	// guess.
	FinishedAt      time.Time `json:"finished_at,omitempty"`
	FinishedAtKnown bool      `json:"finished_at_known"`
}

// DispatchClaims returns every dispatch reservation row for the ledger,
// oldest first. This is the single truth both the CLI and the dashboard read;
// nothing here invents capacity or outcomes.
func (l *Ledger) DispatchClaims(ctx context.Context) ([]DispatchClaim, error) {
	withOutcomeNS := true
	rows, err := l.db.QueryContext(ctx, `SELECT action_key, owner, lease_until_ns, outcome, created_ns, outcome_ns FROM action_journal WHERE scope=? ORDER BY created_ns ASC, action_key ASC`, dispatchJournalScope)
	if err != nil {
		// A read-only consumer may open a ledger that predates the
		// outcome timestamp. Its rows then have no finish time, which
		// is unknown rather than guessed.
		if !strings.Contains(err.Error(), "no such column") {
			return nil, err
		}
		withOutcomeNS = false
		rows, err = l.db.QueryContext(ctx, `SELECT action_key, owner, lease_until_ns, outcome, created_ns FROM action_journal WHERE scope=? ORDER BY created_ns ASC, action_key ASC`, dispatchJournalScope)
		if err != nil {
			return nil, err
		}
	}
	defer rows.Close()
	out := []DispatchClaim{}
	for rows.Next() {
		var key, outcome string
		var worker string
		var leaseNS, createdNS int64
		var outcomeNS int64
		dest := []any{&key, &worker, &leaseNS, &outcome, &createdNS}
		if withOutcomeNS {
			dest = append(dest, &outcomeNS)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		parts := strings.SplitN(key, "\x00", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("stored dispatch claim has a malformed key")
		}
		claim := DispatchClaim{
			Repo:       parts[0],
			Role:       parts[1],
			Job:        parts[2],
			Worker:     worker,
			Held:       outcome == "",
			Outcome:    outcome,
			LeaseUntil: time.Unix(0, leaseNS).UTC(),
		}
		if createdNS != 0 {
			claim.HeldSince = time.Unix(0, createdNS).UTC()
			claim.HeldSinceKnown = true
		}
		if outcomeNS != 0 {
			claim.FinishedAt = time.Unix(0, outcomeNS).UTC()
			claim.FinishedAtKnown = true
		}
		out = append(out, claim)
	}
	return out, rows.Err()
}
