package vcto

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestReadLinearDirectoryNamesMembers(t *testing.T) {
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		switch p.Name {
		case "list_teams":
			return &mcp.CallToolResult{StructuredContent: map[string]any{
				"teams": []any{map[string]any{"id": "team-1", "name": "Vala", "key": "VAL"}},
			}}, nil
		case "list_users":
			return &mcp.CallToolResult{StructuredContent: map[string]any{
				"users": []any{
					map[string]any{"id": "user-b", "displayName": "Bea", "email": "bea@example.com"},
					map[string]any{"id": "user-a", "name": "Ada"},
				},
			}}, nil
		default:
			t.Fatalf("unexpected tool %s", p.Name)
			return nil, nil
		}
	})
	got, err := readLinearDirectory(context.Background(), caller)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Teams) != 1 || got.Teams[0].Name != "Vala" || got.Teams[0].Key != "VAL" || got.Teams[0].ID != "team-1" {
		t.Fatalf("teams: %+v", got.Teams)
	}
	if len(got.Members) != 2 || got.Members[0].Name != "Ada" || got.Members[1].Name != "Bea" || got.Members[1].Email != "bea@example.com" {
		t.Fatalf("members: %+v", got.Members)
	}
}
