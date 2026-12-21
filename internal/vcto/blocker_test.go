package vcto

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestReadLinearMCPBlockers proves relations.blockedBy flows from the MCP
// page into ObservedIssue, preferring the human identifier over the UUID.
func TestReadLinearMCPBlockers(t *testing.T) {
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		args := p.Arguments.(map[string]any)
		fields, _ := args["fields"].([]string)
		if !slicesContainsString(fields, "relations") {
			t.Fatalf("expected relations in requested fields, got %#v", fields)
		}
		page := map[string]any{
			"issues": []any{map[string]any{
				"id": "DEMO-42", "uuid": "stable", "title": "Work", "teamId": "team-id",
				"status": "In Review", "statusType": "started", "updatedAt": "2026-11-18T02:00:00Z",
				"relations": map[string]any{"blockedBy": []any{
					map[string]any{"id": "DEMO-41", "uuid": "blocker-a"},
					map[string]any{"uuid": "blocker-b"}, // no id: falls back to UUID
				}},
			}},
			"hasNextPage": false,
		}
		data, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
	})
	got, err := readLinearMCP(context.Background(), caller, "team-id")
	if err != nil {
		t.Fatalf("readLinearMCP: %v", err)
	}
	if len(got) != 1 || len(got[0].BlockedBy) != 2 {
		t.Fatalf("unexpected blockers: %+v", got)
	}
	if got[0].BlockedBy[0] != "DEMO-41" || got[0].BlockedBy[1] != "blocker-b" {
		t.Fatalf("unexpected blocker refs: %+v", got[0].BlockedBy)
	}
}

// TestReadLinearMCPFieldsRejectedFallsBack proves the explicit field list
// being rejected downgrades to a plain read exactly once, while a genuine
// error still surfaces.
func TestReadLinearMCPFieldsRejectedFallsBack(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wantErr    bool
		wantCalls  int
		fieldsErr  string
		genuineErr string
	}{
		{name: "field list rejected", fieldsErr: "unknown argument fields", wantCalls: 4},
		{name: "genuine failure", genuineErr: "connection reset", wantErr: true, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
				calls++
				args := p.Arguments.(map[string]any)
				_, hasFields := args["fields"]
				if tc.genuineErr != "" {
					return nil, errorString(tc.genuineErr)
				}
				if hasFields && tc.fieldsErr != "" {
					return nil, errorString(tc.fieldsErr)
				}
				page := map[string]any{
					"issues": []any{map[string]any{
						"id": "DEMO-42", "uuid": "stable", "title": "Work", "teamId": "team-id",
						"status": "Todo", "statusType": "unstarted", "updatedAt": "2026-11-18T02:00:00Z",
					}},
					"hasNextPage": false,
				}
				data, err := json.Marshal(page)
				if err != nil {
					t.Fatal(err)
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
			})
			got, err := readLinearMCP(context.Background(), caller, "team-id")
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), tc.genuineErr) {
					t.Fatalf("expected genuine error, got %v", err)
				}
			} else if err != nil || len(got) != 1 {
				t.Fatalf("fallback read failed: %+v %v", got, err)
			}
			if calls != tc.wantCalls {
				t.Fatalf("expected %d calls, got %d", tc.wantCalls, calls)
			}
		})
	}
}

// TestReconcileResolvesBlockers proves UUID blocker references resolve to
// canonical identifiers, unresolvable references are kept verbatim, and the
// result is sorted and deduplicated.
func TestReconcileResolvesBlockers(t *testing.T) {
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	issues := []ObservedIssue{
		{ID: "uuid-b", Identifier: "DEMO-41", Team: "team", Title: "Blocker", State: "in_progress", UpdatedAt: now},
		{ID: "uuid-a", Identifier: "demo-42", Team: "team", Title: "Blocked", State: "in_review", UpdatedAt: now,
			BlockedBy: []string{"uuid-b", "OUTSIDE-9", "uuid-a"}},
	}
	sources := Sources{GitHubObservedAt: now, LinearObservedAt: now}
	view, _, err := observation{Sources: sources, Issues: issues}.view(now, false)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	var target *Issue
	for i := range view.InReview {
		if view.InReview[i].ID == "uuid-a" {
			target = &view.InReview[i]
		}
	}
	if target == nil {
		t.Fatalf("blocked issue not projected: %+v", view.InReview)
	}
	want := []string{"DEMO-41", "OUTSIDE-9"}
	if len(target.Blockers) != 2 || target.Blockers[0] != want[0] || target.Blockers[1] != want[1] {
		t.Fatalf("unexpected blockers: %+v", target.Blockers)
	}
}

// TestSnapshotFixtureWithBlockers proves the fixture path accepts blockers
// and preserves them through projection.
func TestSnapshotFixtureWithBlockers(t *testing.T) {
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	fixtureBody := `{
		"sources": {"github_observed_at":"2026-11-18T01:59:00Z","linear_observed_at":"2026-11-18T02:00:00Z"},
		"pull_requests": [],
		"issues": [
			{"id":"blocked-1","title":"Blocked work","state":"in_progress","state_changed_at":"2026-11-18T01:00:00Z","blockers":["DEMO-41","DEMO-42"]}
		]
	}`
	s, err := ReadSnapshot(strings.NewReader(fixtureBody), now)
	if err != nil {
		t.Fatalf("ReadSnapshot: %v", err)
	}
	if len(s.InProgress) != 1 || len(s.InProgress[0].Blockers) != 2 {
		t.Fatalf("blockers not preserved: %+v", s.InProgress)
	}
}

func TestSnapshotRejectsEmptyBlocker(t *testing.T) {
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	fixtureBody := `{
		"sources": {"github_observed_at":"2026-11-18T01:59:00Z","linear_observed_at":"2026-11-18T02:00:00Z"},
		"pull_requests": [],
		"issues": [
			{"id":"blocked-1","title":"Blocked work","state":"in_progress","state_changed_at":"2026-11-18T01:00:00Z","blockers":["  "]}
		]
	}`
	if _, err := ReadSnapshot(strings.NewReader(fixtureBody), now); err == nil {
		t.Fatal("expected empty blocker reference to be rejected")
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }

func slicesContainsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
