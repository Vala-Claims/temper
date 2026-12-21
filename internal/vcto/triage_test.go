package vcto

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPreviewTriage(t *testing.T) {
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, team, description, relations, cycles string
		blockers                                   int
		fail                                       bool
	}{
		{"ready", "team", "## Acceptance criteria\n- Tests pass", `{"blockedBy":[]}`, `[{"id":"cycle","isCurrent":true,"startsAt":"2026-11-17T00:00:00Z","endsAt":"2026-11-24T00:00:00Z"}]`, 0, false},
		// Linear's Markdown normalizer rewrites "- " bullets to "* " on save;
		// criteria written that way must still count as present.
		{"asterisk bullets from editor normalization", "team", "## Acceptance criteria\n* Tests pass\n* Docs updated", `{"blockedBy":[]}`, `[{"id":"cycle","isCurrent":true,"startsAt":"2026-11-17T00:00:00Z","endsAt":"2026-11-24T00:00:00Z"}]`, 0, false},
		{"plus bullets", "team", "## Acceptance criteria\n+ Tests pass", `{"blockedBy":[]}`, `[{"id":"cycle","isCurrent":true,"startsAt":"2026-11-17T00:00:00Z","endsAt":"2026-11-24T00:00:00Z"}]`, 0, false},
		{"wrong team", "other", "", `null`, `[]`, 0, true},
		{"incomplete criteria and blockers", "team", "## Acceptance criteria\n- [ ]", `{"blockedBy":["blocking-id"]}`, `[]`, 2, false},
		{"no cycle", "team", "## Acceptance criteria\n- Tests pass", `{"blockedBy":[]}`, `[]`, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
				var body []byte
				switch p.Name {
				case "get_issue":
					body, _ = json.Marshal(map[string]any{"id": "VAL-42", "teamId": tc.team, "statusType": "triage", "description": tc.description, "updatedAt": now, "relations": json.RawMessage(tc.relations)})
				case "list_issue_statuses":
					body = []byte(`[{"id":"todo","type":"unstarted","name":"Todo"}]`)
				case "list_cycles":
					body = []byte(tc.cycles)
				default:
					t.Fatalf("unexpected tool %s", p.Name)
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
			})
			p, err := previewTriage(context.Background(), caller, "VAL-42", "team", "demo/api", "owner", now, nil)
			if (err != nil) != tc.fail || len(p.Blockers) != tc.blockers {
				t.Fatalf("unexpected preview %+v, %v", p, err)
			}
			if tc.name == "ready" && (p.Cycle != "cycle" || p.TodoState != "todo" || p.Priority != 1 || p.Owner != "owner" || !p.ExpectedUpdatedAt.Equal(now)) {
				t.Fatalf("incorrect proposed state %+v", p)
			}
		})
	}
}
