package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// LinearParty is a Linear team or member. ID is the UUID the write tools
// require; Name is what an operator picks.
type LinearParty struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Key   string `json:"key,omitempty"`
	Email string `json:"email,omitempty"`
}

// LinearDirectory is the workspace's teams and members, named.
type LinearDirectory struct {
	Teams   []LinearParty `json:"teams"`
	Members []LinearParty `json:"members"`
}

// ListLinearDirectory reads teams and users from the authorized Linear MCP
// profile. Names come from Linear; the UUID stays the value sent to triage
// and assign.
func ListLinearDirectory(ctx context.Context, profile string, stderr io.Writer) (LinearDirectory, error) {
	transport, err := linearMCPTransport(ctx, profile, stderr)
	if err != nil {
		return LinearDirectory{}, err
	}
	session, err := openLinearMCPSession(ctx, transport)
	if err != nil {
		return LinearDirectory{}, err
	}
	defer session.Close()
	return readLinearDirectory(ctx, session)
}

func readLinearDirectory(ctx context.Context, caller linearToolCaller) (LinearDirectory, error) {
	teams, err := readLinearParties(ctx, caller, "list_teams")
	if err != nil {
		return LinearDirectory{}, err
	}
	members, err := readLinearParties(ctx, caller, "list_users")
	if err != nil {
		return LinearDirectory{}, err
	}
	return LinearDirectory{Teams: teams, Members: members}, nil
}

func readLinearParties(ctx context.Context, caller linearToolCaller, tool string) ([]LinearParty, error) {
	result, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]any{}})
	if err != nil {
		return nil, fmt.Errorf("Linear MCP %s: %w", tool, err)
	}
	if result == nil || result.IsError {
		return nil, fmt.Errorf("Linear MCP %s rejected the request", tool)
	}
	var raw []byte
	if result.StructuredContent != nil {
		raw, err = json.Marshal(result.StructuredContent)
		if err != nil {
			return nil, err
		}
	} else if len(result.Content) == 1 {
		if text, ok := result.Content[0].(*mcp.TextContent); ok {
			raw = []byte(text.Text)
		}
	}
	parties, err := decodeLinearParties(raw)
	if err != nil {
		return nil, fmt.Errorf("Linear MCP %s: %w", tool, err)
	}
	return parties, nil
}

func decodeLinearParties(raw []byte) ([]LinearParty, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty response")
	}
	var wrapped map[string]json.RawMessage
	if json.Unmarshal(raw, &wrapped) == nil {
		for _, key := range []string{"users", "members", "teams", "nodes"} {
			if body, ok := wrapped[key]; ok {
				return decodeLinearPartyList(body)
			}
		}
	}
	return decodeLinearPartyList(raw)
}

func decodeLinearPartyList(raw []byte) ([]LinearParty, error) {
	var rows []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
		Key         string `json:"key"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("unreadable party list: %w", err)
	}
	out := make([]LinearParty, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(row.DisplayName)
		if name == "" {
			name = strings.TrimSpace(row.Name)
		}
		if name == "" {
			name = strings.TrimSpace(row.Key)
		}
		id := strings.TrimSpace(row.ID)
		if id == "" || name == "" {
			continue
		}
		out = append(out, LinearParty{ID: id, Name: name, Key: strings.TrimSpace(row.Key), Email: strings.TrimSpace(row.Email)})
	}
	slices.SortFunc(out, func(a, b LinearParty) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}
