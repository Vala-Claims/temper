package vcto

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPRHandoff(t *testing.T) {
	const issueID = "00000000-0000-4000-8000-000000000006"
	const link = "https://github.com/demo/api/pull/7"
	now := time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)
	head := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, branch, wantState, wantErr                             string
		apply, draft, partial, already, changed, stale, zeroExpected bool
		writes                                                       int
	}{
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
			readCount, writes := 0, 0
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
					return &mcp.CallToolResult{StructuredContent: map[string]any{"id": "VAL-42", "uuid": issueID, "teamId": "team", "status": status, "statusType": "started", "assigneeId": "owner", "updatedAt": now, "attachments": links}}, nil
				case "list_issue_statuses":
					return &mcp.CallToolResult{StructuredContent: []map[string]string{{"id": "review", "type": "started", "name": "In Review"}}}, nil
				case "save_issue":
					writes++
					args := p.Arguments.(map[string]any)
					links, ok := args["links"].([]map[string]string)
					if args["id"] != issueID || args["state"] != "review" || len(args) != 3 || !ok || len(links) != 1 || links[0]["url"] != link {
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
				return handoffPRToLinear(ctx, ledger, caller, readPR, "VAL-42", "team", "demo/api", "owner", 7, head, expected)
			}
			got, err := invoke()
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
