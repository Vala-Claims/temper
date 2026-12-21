package vcto

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// assignStateRow is the subset of an issue needed to guard the
// Todo -> In Progress transition.
type assignStateRow struct {
	ID, UUID, TeamID, Status, StatusType, AssigneeID string
	UpdatedAt, ArchivedAt                            time.Time
}

// noRunIDLaunchError decides what assign --apply reports when dispatch
// produced no run ID. already_reserved (replay of a completed job) and
// queued (no eligible worker) are legitimate outcomes the operator must
// see: they return nil so the caller reports the decision as-is, without
// any Linear transition. Any other state means dispatch failed in an
// unexpected way: fail loudly, issue stays Todo, nothing is transitioned.
// The caller's result (preview + attached launch) is preserved unchanged.
func noRunIDLaunchError(launch LaunchResult) error {
	switch launch.Decision.State {
	case "already_reserved", "queued":
		return nil
	default:
		return fmt.Errorf("dispatch produced no run ID (state %q); issue left in Todo for operator inspection", launch.Decision.State)
	}
}

// markInProgress moves an assigned issue from Todo to In Progress once a
// dispatched run is confirmed. The plan requires this transition ("only mark
// In Progress after a run is leased and confirmed") but nothing in the chain
// performed it: handoff requires statusType=started, so without this write
// every full cycle dead-locks at Todo (found by a pilot).
//
// Like every Temper Linear write it is guarded: expected revision, a ledger
// claim, a preflight re-read, and a read-back verification. An uncertain
// write leaves the claim for operator inspection.
func markInProgress(ctx context.Context, ledger *Ledger, caller linearToolCaller, issue, team, repo, owner string, expected time.Time, stderr io.Writer) error {
	readIssue := func(id string) (assignStateRow, error) {
		var row assignStateRow
		err := callAssignTool(ctx, caller, "get_issue", map[string]any{
			"id": id, "fields": []string{"id", "uuid", "teamId", "status", "statusType", "assigneeId", "updatedAt", "archivedAt"},
		}, &row)
		if err != nil {
			return row, err
		}
		uid, err := uuid.Parse(row.UUID)
		if err != nil || uid.String() != row.UUID || row.ID != issue || row.TeamID != team || row.UpdatedAt.IsZero() || !row.ArchivedAt.IsZero() {
			return row, fmt.Errorf("Linear issue does not match the requested team or is not active")
		}
		return row, nil
	}
	row, err := readIssue(issue)
	if err != nil {
		return err
	}
	if row.StatusType == "completed" || row.StatusType == "canceled" {
		return fmt.Errorf("issue is %s; it cannot be moved to In Progress", row.Status)
	}
	if row.StatusType == "started" {
		return nil // already In Progress / In Review — idempotent
	}
	if row.StatusType != "unstarted" {
		return fmt.Errorf("expected a Todo issue, found %s", row.Status)
	}
	if row.AssigneeID != owner {
		return fmt.Errorf("issue assignee differs from the configured owner")
	}
	if !expected.IsZero() && !row.UpdatedAt.Equal(expected) {
		return fmt.Errorf("issue revision differs from the preview; rerun assign without --apply")
	}
	// Unique In Progress status, same rule as handoff's In Review lookup.
	var statuses []struct{ ID, Type, Name string }
	if err := callAssignTool(ctx, caller, "list_issue_statuses", map[string]any{"team": team}, &statuses); err != nil {
		return err
	}
	state := ""
	for _, s := range statuses {
		if s.Type == "started" && strings.EqualFold(s.Name, "In Progress") && s.ID != "" {
			if state != "" {
				return fmt.Errorf("no unique In Progress status")
			}
			state = s.ID
		}
	}
	if state == "" {
		return fmt.Errorf("no unique In Progress status")
	}
	if ledger == nil {
		return fmt.Errorf("a shared ledger is required to record the In Progress transition")
	}
	scope, err := Enroll([]string{repo}, []string{team})
	if err != nil {
		return err
	}
	key := fmt.Sprintf("assign:%s:%s", row.UUID, expected.UTC().Format(time.RFC3339Nano))
	claimed, err := ledger.ClaimAction(ctx, scope, key, "linear", time.Now().Add(time.Minute))
	if err != nil {
		return err
	}
	if !claimed {
		return fmt.Errorf("In Progress transition already attempted for this issue revision; inspect Linear before retrying")
	}
	// Preflight: nothing changed since the read above.
	latest, err := readIssue(row.UUID)
	if err != nil {
		return fmt.Errorf("preflight could not verify issue; no update submitted: %w", err)
	}
	if latest.UUID != row.UUID || !latest.UpdatedAt.Equal(row.UpdatedAt) || latest.StatusType != row.StatusType {
		return fmt.Errorf("issue changed before updating; no update submitted")
	}
	// Linear has no compare-and-swap; never replay an uncertain write —
	// always read back, and require the EXACT state that was written: any
	// other outcome (including a concurrent move to a different started
	// status) is unverified, not success.
	_, _ = caller.CallTool(ctx, &mcp.CallToolParams{Name: "save_issue", Arguments: map[string]any{
		"id": row.UUID, "state": state,
	}})
	got, err := readIssue(row.UUID)
	if err != nil || got.StatusType != "started" || !strings.EqualFold(got.Status, "In Progress") {
		return fmt.Errorf("Linear In Progress transition could not be verified; journal claim retained, inspect the issue before retrying")
	}
	ok, err := ledger.FinishAction(ctx, scope, key, "linear", "started:"+got.Status)
	if err != nil || !ok {
		return fmt.Errorf("Linear shows In Progress but the journal could not record verification; inspect before retrying")
	}
	return nil
}
