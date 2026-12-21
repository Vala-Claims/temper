package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ApplyTriage updates one explicitly routed issue and verifies the result in Linear.
func ApplyTriage(ctx context.Context, ledger *Ledger, profile, issue, team, repo, owner string, expected time.Time, stderr io.Writer) (TriagePlan, error) {
	s, err := openTriageSession(ctx, profile, issue, team, repo, owner, stderr)
	if err != nil {
		return TriagePlan{}, err
	}
	defer s.Close()
	return applyTriage(ctx, ledger, s, issue, team, repo, owner, expected, time.Now)
}

func applyTriage(ctx context.Context, ledger *Ledger, caller linearToolCaller, issue, team, repo, owner string, expected time.Time, clock func() time.Time) (TriagePlan, error) {
	plan, err := previewTriage(ctx, caller, issue, team, repo, owner, clock(), nil)
	if err != nil {
		return plan, err
	}
	if expected.IsZero() || !plan.ExpectedUpdatedAt.Equal(expected) {
		return plan, fmt.Errorf("issue revision differs from the preview; rerun triage without --apply")
	}
	if len(plan.Blockers) > 0 {
		return plan, fmt.Errorf("triage blocked: %s", strings.Join(plan.Blockers, "; "))
	}
	id, err := uuid.Parse(plan.IssueUUID)
	if err != nil || id.String() != plan.IssueUUID {
		return plan, fmt.Errorf("Linear did not return a stable issue UUID")
	}

	// The journal is shared across repository routes for the same Linear team.
	scope, err := Enroll([]string{"vcto/triage"}, []string{team})
	if err != nil {
		return plan, err
	}
	key := "triage:" + plan.IssueUUID + ":" + expected.UTC().Format(time.RFC3339Nano)
	claimed, err := ledger.ClaimAction(ctx, scope, key, "linear", clock().Add(time.Minute))
	if err != nil {
		return plan, err
	}
	if !claimed {
		return plan, fmt.Errorf("triage has already been attempted for this issue revision; inspect Linear before retrying")
	}

	latest, err := previewTriage(ctx, caller, issue, team, repo, owner, clock(), nil)
	if err != nil {
		return plan, fmt.Errorf("preflight could not verify issue; no update submitted: %w", err)
	}
	if latest.IssueUUID != plan.IssueUUID || !latest.ExpectedUpdatedAt.Equal(expected) || len(latest.Blockers) != 0 || latest.Cycle != plan.Cycle || latest.TodoState != plan.TodoState {
		return plan, fmt.Errorf("issue or routing changed before updating; no update submitted")
	}
	// Linear does not offer a compare-and-swap argument. Always read back, even if
	// save_issue times out or returns an error; never replay an uncertain write.
	_, _ = caller.CallTool(ctx, &mcp.CallToolParams{Name: "save_issue", Arguments: map[string]any{
		"id": plan.IssueUUID, "priority": plan.Priority, "assignee": plan.Owner, "state": plan.TodoState, "cycle": plan.Cycle,
	}})
	var got struct {
		ID, UUID, TeamID, Status, StatusType, AssigneeID, CycleID string
		Priority                                                  json.RawMessage
	}
	err = readTriageTool(ctx, caller, "get_issue", map[string]any{"id": plan.IssueUUID, "fields": []string{"id", "uuid", "teamId", "status", "statusType", "assigneeId", "cycleId", "priority"}}, &got)
	if err != nil || got.ID != issue || got.UUID != plan.IssueUUID || got.TeamID != team || got.StatusType != "unstarted" || !strings.EqualFold(got.Status, "Todo") || got.AssigneeID != plan.Owner || got.CycleID != plan.Cycle || !urgentPriority(got.Priority) {
		return plan, fmt.Errorf("Linear update could not be verified; journal claim retained, inspect the issue before retrying")
	}
	ok, err := ledger.FinishAction(ctx, scope, key, "linear", "verified")
	if err != nil || !ok {
		return plan, fmt.Errorf("Linear shows the requested update, but the journal could not record verification; inspect before retrying")
	}
	return plan, nil
}

func urgentPriority(raw json.RawMessage) bool {
	var number int
	if json.Unmarshal(raw, &number) == nil && number == 1 {
		return true
	}
	var name string
	return json.Unmarshal(raw, &name) == nil && strings.EqualFold(name, "urgent")
}
