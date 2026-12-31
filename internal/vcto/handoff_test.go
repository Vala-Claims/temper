package vcto

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPRHandoff(t *testing.T) {
	const teamID = "00000000-0000-4000-8000-000000000001"
	const issueID = "00000000-0000-4000-8000-000000000006"
	const owner = "00000000-0000-4000-8000-000000000007"
	const other = "00000000-0000-4000-8000-000000000008"
	const link = "https://github.com/demo/api/pull/7"
	now := time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)
	head := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, branch, wantState, wantErr                             string
		badIssue, badAssignee                                        string
		drift, noClaim                                               bool
		apply, draft, partial, already, changed, stale, zeroExpected bool
		writes                                                       int
		unpinned, unassigned, reassigned, mismatch                   bool
		archived, inactive, wrongTeam, changedAfterSave              bool
	}{
		{name: "cross-author dispatch", branch: "another/val-42", unpinned: true, apply: true, zeroExpected: true, wantState: "linked", writes: 1},
		{name: "nil issue", badIssue: uuid.Nil.String(), unpinned: true, apply: true, noClaim: true, wantErr: "team and owner"},
		{name: "malformed issue", badIssue: "bad", unpinned: true, apply: true, noClaim: true, wantErr: "team and owner"},
		{name: "missing assignee", unpinned: true, unassigned: true, apply: true, noClaim: true, wantErr: "assignee"},
		{name: "nil inferred assignee", badAssignee: uuid.Nil.String(), unpinned: true, apply: true, noClaim: true, wantErr: "assignee"},
		{name: "malformed inferred assignee", badAssignee: "builder", unpinned: true, apply: true, noClaim: true, wantErr: "assignee"},
		{name: "nil assignee with pin", badAssignee: uuid.Nil.String(), apply: true, noClaim: true, wantErr: "team and owner"},
		{name: "malformed assignee with pin", badAssignee: "builder", apply: true, noClaim: true, wantErr: "team and owner"},
		{name: "unpinned revision drift", unpinned: true, apply: true, zeroExpected: true, drift: true, wantErr: "changed during preflight"},
		{name: "unpinned uncertain retry", unpinned: true, apply: true, zeroExpected: true, partial: true, wantErr: "could not be verified", writes: 1},
		{name: "changed assignee same revision", unpinned: true, apply: true, reassigned: true, wantErr: "team and owner"},
		{name: "changed assignee on readback", unpinned: true, apply: true, changedAfterSave: true, writes: 1, wantErr: "could not be verified"},
		{name: "existing link without owner pin", unpinned: true, apply: true, already: true, wantState: "already_linked"},
		{name: "pinned mismatch", mismatch: true, wantErr: "team and owner"},
		{name: "wrong team", unpinned: true, wrongTeam: true, wantErr: "team and owner"},
		{name: "archived", unpinned: true, archived: true, wantErr: "not active"},
		{name: "inactive", unpinned: true, inactive: true, wantErr: "In Progress"},
		{name: "unticketed", unpinned: true, branch: "other/fix", wantErr: "unambiguously"},
		{name: "different issue", unpinned: true, branch: "other/val-43", wantErr: "unambiguously"},
		{name: "preview", wantState: "preview"},
		{name: "verified despite lost response", apply: true, wantState: "linked", writes: 1},
		{name: "fresh revision pin (automation)", apply: true, zeroExpected: true, wantState: "linked", writes: 1},
		{name: "already linked", apply: true, already: true, wantState: "already_linked"},
		{name: "ambiguous branch", branch: "work/val-42-and-val-43", wantErr: "unambiguously"},
		{name: "month-like branch token", branch: "james/val-42-signed-nov-2026-stamps", wantState: "preview"},
		{name: "draft", draft: true, wantErr: "non-draft"},
		{name: "stale issue", apply: true, stale: true, wantErr: "revision differs"},
		{name: "changed head", apply: true, changed: true, wantErr: "expected head"},
		{name: "unverified link", apply: true, partial: true, wantErr: "could not be verified", writes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			var ledger *Ledger
			if tc.apply {
				var err error
				ledger, err = OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer ledger.Close()
			}
			id := issueID
			if tc.badIssue != "" {
				id = tc.badIssue
			}
			readCount, writes, issueReads := 0, 0, 0
			readPR := func(context.Context) (handoffPR, error) {
				readCount++
				branch := tc.branch
				if branch == "" {
					branch = "cursor/val-42-fix"
				}
				sha := head
				if tc.changed && readCount > 1 {
					sha = strings.Repeat("b", 40)
				}
				return handoffPR{Number: 7, State: "OPEN", IsDraft: tc.draft, HeadRefOid: sha, HeadRefName: branch}, nil
			}
			caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
				switch p.Name {
				case "get_issue":
					status := "In Progress"
					links := []map[string]string{}
					if tc.already || writes > 0 {
						status = "In Review"
						if !tc.partial {
							links = append(links, map[string]string{"url": link})
						}
					}
					issueReads++
					revision := now
					if tc.drift && issueReads > 1 {
						revision = now.Add(time.Second)
					}
					assignee, team := owner, teamID
					if tc.badAssignee != "" {
						assignee = tc.badAssignee
					}
					if tc.unassigned {
						assignee = ""
					}
					if tc.mismatch || (tc.reassigned && readCount > 1) || (tc.changedAfterSave && writes > 0) {
						assignee = other
					}
					if tc.wrongTeam {
						team = "other"
					}
					var archived time.Time
					if tc.archived {
						archived = now
					}
					if tc.inactive {
						status = "Todo"
					}
					return &mcp.CallToolResult{StructuredContent: map[string]any{"archivedAt": archived, "id": "VAL-42", "uuid": id, "teamId": team, "status": status, "statusType": "started", "assigneeId": assignee, "updatedAt": revision, "attachments": links}}, nil
				case "list_issue_statuses":
					return &mcp.CallToolResult{StructuredContent: []map[string]string{{"id": "review", "type": "started", "name": "In Review"}}}, nil
				case "save_issue":
					writes++
					args := p.Arguments.(map[string]any)
					links, ok := args["links"].([]map[string]string)
					if args["id"] != id || args["state"] != "review" || len(args) != 3 || !ok || len(links) != 1 || links[0]["url"] != link {
						t.Fatalf("unexpected update: %v", args)
					}
					return nil, errors.New("transport closed")
				default:
					t.Fatalf("unexpected call: %s", p.Name)
					return nil, nil
				}
			})
			expected := now
			if tc.stale {
				expected = now.Add(-time.Second)
			}
			if tc.zeroExpected {
				expected = time.Time{}
			}
			invoke := func() (PRHandoff, error) {
				pin := owner
				if tc.unpinned {
					pin = ""
				}
				return handoffPRToLinear(ctx, ledger, caller, readPR, "VAL-42", teamID, "demo/api", pin, 7, head, expected)
			}
			got, err := invoke()
			if tc.noClaim {
				var claims int
				if err := ledger.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM action_journal").Scan(&claims); err != nil {
					t.Fatal(err)
				}
				if claims != 0 || writes != 0 {
					t.Errorf("invalid identity produced %d claims and %d writes", claims, writes)
				}
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("unexpected error %v", err)
				}
			} else if err != nil || got.State != tc.wantState || got.URL != link {
				t.Fatalf("unexpected handoff %+v %v", got, err)
			}
			if tc.partial {
				if _, err := invoke(); err == nil || !strings.Contains(err.Error(), "already attempted") {
					t.Fatalf("uncertain update was not retained: %v", err)
				}
			}
			if writes != tc.writes {
				t.Fatalf("got %d writes, want %d", writes, tc.writes)
			}
		})
	}
}

// An invalid repository stops the real dispatch path before any transport opens.
func TestDispatchHandoffOwnerScope(t *testing.T) {
	const team = "00000000-0000-4000-8000-000000000001"
	for _, tc := range []struct{ name, team, owner, want string }{
		{"optional", team, "", "invalid GitHub repository"},
		{"nil team", uuid.Nil.String(), "", "canonical Linear UUIDs"},
		{"nil pin", team, uuid.Nil.String(), "canonical Linear UUIDs"},
		{"invalid team", "bad", "", "canonical Linear UUIDs"},
		{"login pin", team, "builder", "canonical Linear UUIDs"},
		{"explicit pin", team, team, "invalid GitHub repository"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := dispatchHandoff(context.Background(), nil, "default", "VAL-42", tc.team, "invalid", tc.owner, 7, strings.Repeat("a", 40), time.Time{}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("unexpected error %v", err)
			}
		})
	}
	_, err := openTriageSession(context.Background(), "default", "VAL-42", team, "invalid", "", nil)
	if err == nil || !strings.Contains(err.Error(), "canonical Linear UUIDs") {
		t.Fatalf("triage accepted empty owner: %v", err)
	}
	_, err = HandoffPR(context.Background(), nil, "default", "VAL-42", team, "invalid", "", 7, strings.Repeat("a", 40), time.Time{}, nil)
	if err == nil || !strings.Contains(err.Error(), "canonical Linear UUIDs") {
		t.Fatalf("manual handoff accepted empty owner: %v", err)
	}
}
