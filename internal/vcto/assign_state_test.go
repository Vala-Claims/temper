package vcto

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// markHarness wires a fake Linear caller whose issue starts in the given
// status, plus a real temp ledger.
func markHarness(t *testing.T, status, statusType string, mutateAfterSave bool) (linearToolCaller, *Ledger, *int, string) {
	t.Helper()
	ledger, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	issueUUID := "00000000-0000-4000-8000-000000000003"
	team := "00000000-0000-4000-8000-000000000004"
	owner := "00000000-0000-4000-8000-000000000005"
	// Fixed revision: markInProgress's expected-revision guard compares
	// against the live read, so the fixture must return a stable value.
	revision := markRevision
	curStatus, curType := status, statusType
	saves := 0
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		switch p.Name {
		case "get_issue":
			body, _ := json.Marshal(map[string]any{
				"id": "DEV-887", "uuid": issueUUID, "teamId": team,
				"status": curStatus, "statusType": curType,
				"assigneeId": owner, "updatedAt": revision,
			})
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
		case "list_issue_statuses":
			body := []byte(`[{"id":"inprogress-id","type":"started","name":"In Progress"},{"id":"review-id","type":"started","name":"In Review"}]`)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
		case "save_issue":
			saves++
			if mutateAfterSave {
				// Simulate a concurrent writer: status silently differs.
				curStatus, curType = "In Review", "started"
			} else {
				curStatus, curType = "In Progress", "started"
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"ok":true}`}}}, nil
		}
		t.Fatalf("unexpected tool %s", p.Name)
		return nil, nil
	})
	return caller, ledger, &saves, owner
}

// markRevision is the fixture's stable issue revision; tests pass it as the
// expected revision so the guard compares equal against the harness read.
var markRevision = time.Date(2026, 11, 21, 7, 0, 0, 0, time.UTC)

const (
	markIssue = "DEV-887"
	markTeam  = "00000000-0000-4000-8000-000000000004"
	markOwner = "00000000-0000-4000-8000-000000000005"
	markRepo  = "example/temper"
)

// callMark invokes markInProgress with the fixture's expected revision.
func callMark(caller linearToolCaller, ledger *Ledger) error {
	return markInProgress(context.Background(), ledger, caller, markIssue, markTeam, markRepo, markOwner, markRevision, testStderr())
}

// TestMarkInProgressTransitionsTodo proves the missing chain step: a
// confirmed dispatch moves Todo -> In Progress with a verified write.
func TestMarkInProgressTransitionsTodo(t *testing.T) {
	caller, ledger, saves, _ := markHarness(t, "Todo", "unstarted", false)
	if err := callMark(caller, ledger); err != nil {
		t.Fatalf("markInProgress: %v", err)
	}
	if *saves != 1 {
		t.Fatalf("expected exactly one save_issue, got %d", *saves)
	}
}

// TestMarkInProgressIdempotentWhenAlreadyStarted: a retry (or an issue an
// operator already moved) must not write again.
func TestMarkInProgressIdempotentWhenAlreadyStarted(t *testing.T) {
	caller, ledger, saves, _ := markHarness(t, "In Progress", "started", false)
	if err := callMark(caller, ledger); err != nil {
		t.Fatalf("markInProgress on already-started issue: %v", err)
	}
	if *saves != 0 {
		t.Fatalf("already-started issue must not be written, saves=%d", *saves)
	}
}

// TestMarkInProgressRejectsTerminalStates proves a completed/canceled issue
// is never dragged back into progress.
func TestMarkInProgressRejectsTerminalStates(t *testing.T) {
	for _, tc := range []struct{ status, typ string }{
		{"Done", "completed"},
		{"Canceled", "canceled"},
	} {
		caller, ledger, saves, _ := markHarness(t, tc.status, tc.typ, false)
		err := callMark(caller, ledger)
		if err == nil || !strings.Contains(err.Error(), "cannot be moved to In Progress") {
			t.Fatalf("%s: expected rejection, got %v", tc.status, err)
		}
		if *saves != 0 {
			t.Fatalf("%s: no write allowed, saves=%d", tc.status, *saves)
		}
	}
}

// TestMarkInProgressRejectsUnexpectedStatus proves only Todo (unstarted)
// transitions — e.g. an issue sitting in Backlog is refused rather than
// force-moved.
func TestMarkInProgressRejectsUnexpectedStatus(t *testing.T) {
	caller, ledger, saves, _ := markHarness(t, "Backlog", "backlog", false)
	err := callMark(caller, ledger)
	if err == nil || !strings.Contains(err.Error(), "expected a Todo issue") {
		t.Fatalf("expected status rejection, got %v", err)
	}
	if *saves != 0 {
		t.Fatalf("no write allowed, saves=%d", *saves)
	}
}

// TestMarkInProgressDetectsConcurrentWrite proves the read-back is
// authoritative: if Linear ends in a different state than requested, the
// write is reported unverified (journal claim retained for inspection).
func TestMarkInProgressDetectsConcurrentWrite(t *testing.T) {
	caller, ledger, saves, _ := markHarness(t, "Todo", "unstarted", true /* mutates to In Review */)
	err := callMark(caller, ledger)
	if err == nil || !strings.Contains(err.Error(), "could not be verified") {
		t.Fatalf("expected verification failure, got %v", err)
	}
	if *saves == 0 {
		t.Fatal("the save was attempted; the failure must be in verification")
	}
}

// TestMarkInProgressRejectsMismatchedOwner proves the assignee guard: an
// issue reassigned away from the configured owner is not transitioned.
func TestMarkInProgressRejectsMismatchedOwner(t *testing.T) {
	caller, ledger, saves, owner := markHarness(t, "Todo", "unstarted", false)
	err := markInProgress(context.Background(), ledger, caller, markIssue, markTeam, markRepo,
		"00000000-0000-0000-0000-000000000000" /* wrong owner */, time.Now().UTC(), testStderr())
	_ = owner
	if err == nil || !strings.Contains(err.Error(), "assignee differs") {
		t.Fatalf("expected owner rejection, got %v", err)
	}
	if *saves != 0 {
		t.Fatalf("no write allowed, saves=%d", *saves)
	}
}

// TestMarkInProgressLedgerClaimBlocksDoubleApply proves the journal guard:
// while a claim for this issue revision is open, a second attempt is
// refused rather than double-writing.
func TestMarkInProgressLedgerClaimBlocksDoubleApply(t *testing.T) {
	caller, ledger, saves, _ := markHarness(t, "Todo", "unstarted", false)
	// Pre-claim the exact key markInProgress derives from the fixture
	// revision — the guard must trip before any Linear write.
	scope, err := Enroll([]string{markRepo}, []string{markTeam})
	if err != nil {
		t.Fatal(err)
	}
	key := "assign:00000000-0000-4000-8000-000000000003:" + markRevision.UTC().Format(time.RFC3339Nano)
	claimed, err := ledger.ClaimAction(context.Background(), scope, key, "linear", time.Now().Add(time.Minute))
	if err != nil || !claimed {
		t.Fatalf("setup claim: claimed=%v err=%v", claimed, err)
	}
	err = callMark(caller, ledger)
	if err == nil || !strings.Contains(err.Error(), "already attempted") {
		t.Fatalf("expected claim refusal, got %v", err)
	}
	if *saves != 0 {
		t.Fatalf("claim refusal must precede any Linear write, saves=%d", *saves)
	}
}

func testStderr() *discardWriter { return &discardWriter{} }

type discardWriter struct{}

func (d *discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// TestNoRunIDLaunchError covers the three no-run-ID dispatch outcomes:
// replays and queued selections report cleanly (no error, no transition),
// anything else fails loudly with the issue left in Todo.
func TestNoRunIDLaunchError(t *testing.T) {
	for _, tc := range []struct {
		state   string
		wantErr bool
	}{
		{"already_reserved", false},
		{"queued", false},
		{"selected", true}, // selected but no run ID = dispatch broke
		{"", true},         // no decision at all
		{"failed", true},
	} {
		t.Run("state="+tc.state, func(t *testing.T) {
			launch := LaunchResult{Decision: DispatchDecision{State: tc.state}}
			err := noRunIDLaunchError(launch)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "no run ID") {
					t.Fatalf("expected loud failure, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("legitimate state %q must not error: %v", tc.state, err)
			}
		})
	}
}
