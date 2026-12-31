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

// TriagePlan is a read-only proposal for one explicitly routed issue.
type TriagePlan struct {
	Issue             string                 `json:"issue"`
	IssueUUID         string                 `json:"issue_uuid,omitempty"`
	Repository        string                 `json:"repository"`
	Owner             string                 `json:"owner"`
	Priority          int                    `json:"priority"`
	TodoState         string                 `json:"todo_state,omitempty"`
	Cycle             string                 `json:"cycle,omitempty"`
	ExpectedUpdatedAt time.Time              `json:"expected_updated_at"`
	Blockers          []string               `json:"blockers"`
	Decider           *TriageDeciderAdvisory `json:"decider,omitempty"`
}

// PreviewTriage resolves a candidate through the authorized Linear MCP profile without writes.
// A non-nil advisor consults the configured decider for advisory suggestions;
// every advisory failure renders the suggestion as absent rather than failing
// the preview.
func PreviewTriage(ctx context.Context, profile, issue, team, repo, owner string, stderr io.Writer, advisor *TriageAdvisor) (TriagePlan, error) {
	s, err := openTriageSession(ctx, profile, issue, team, repo, owner, stderr)
	if err != nil {
		return TriagePlan{}, err
	}
	defer s.Close()
	return previewTriage(ctx, s, issue, team, repo, owner, time.Now(), advisor)
}

// triageAskAdvisory is the injectable seam for the decider consultation so
// preview tests exercise the Linear read path without an HTTP server.
var triageAskAdvisory = defaultTriageAskAdvisory

func defaultTriageAskAdvisory(ctx context.Context, advisor *TriageAdvisor, title, description string) (*TriageDeciderAdvisory, error) {
	return TriageAdvisory(ctx, advisor.Client, advisor.Decider, title, description, advisor.RepoOptions)
}

func openTriageSession(ctx context.Context, profile, issue, team, repo, owner string, stderr io.Writer) (*mcp.ClientSession, error) {
	if !canonicalUUID(owner) {
		return nil, fmt.Errorf("team and owner must be canonical Linear UUIDs")
	}
	return openIssueSession(ctx, profile, issue, team, repo, stderr)
}

func nonzeroLinearUUID(id string) bool {
	return canonicalUUID(id) && id != uuid.Nil.String()
}

// openIssueSession checks issue and team scope. Callers enforce their owner pin.
func openIssueSession(ctx context.Context, profile, issue, team, repo string, stderr io.Writer) (*mcp.ClientSession, error) {
	if !issueRef.MatchString(issue) || issueRef.FindString(issue) != issue {
		return nil, fmt.Errorf("use an exact Linear issue identifier such as VAL-123")
	}
	if !nonzeroLinearUUID(team) {
		return nil, fmt.Errorf("team and owner must be canonical Linear UUIDs")
	}
	if _, err := Enroll([]string{repo}, []string{team}); err != nil {
		return nil, err
	}
	transport, err := linearMCPTransport(ctx, profile, stderr)
	if err != nil {
		return nil, err
	}
	return openLinearMCPSession(ctx, transport)
}

func previewTriage(ctx context.Context, caller linearToolCaller, issue, team, repo, owner string, now time.Time, advisor *TriageAdvisor) (TriagePlan, error) {
	p := TriagePlan{Issue: issue, Repository: repo, Owner: owner, Priority: 1, Blockers: []string{}}
	var row struct {
		ID, UUID, TeamID, StatusType, Description, AssigneeID, CycleID string
		Title                                                          string
		UpdatedAt, ArchivedAt                                          time.Time
		Relations                                                      *struct{ BlockedBy []json.RawMessage }
	}
	err := readTriageTool(ctx, caller, "get_issue", map[string]any{"id": issue, "fields": []string{"id", "uuid", "teamId", "title", "statusType", "description", "updatedAt", "archivedAt", "assigneeId", "cycleId", "relations"}}, &row)
	if err != nil {
		return p, err
	}
	if row.ID != issue || row.TeamID != team {
		return p, fmt.Errorf("Linear issue does not match the requested identifier and enrolled team")
	}
	p.ExpectedUpdatedAt = row.UpdatedAt
	p.IssueUUID = row.UUID
	if advisor != nil {
		// Advisory only: a decider failure, timeout, or unexpected answer
		// renders the block absent and never fails the preview or feeds a
		// gate. Attached before blocker accounting so a blocked issue still
		// carries the suggestion the operator was promised.
		if adv, advErr := triageAskAdvisory(ctx, advisor, row.Title, row.Description); advErr == nil && adv != nil {
			p.Decider = adv
		}
	}
	if row.StatusType != "triage" || !row.ArchivedAt.IsZero() {
		p.Blockers = append(p.Blockers, "not an active Triage issue")
	}
	if row.UpdatedAt.IsZero() {
		p.Blockers = append(p.Blockers, "missing issue revision timestamp")
	}
	if row.AssigneeID != "" && row.AssigneeID != owner {
		p.Blockers = append(p.Blockers, "existing assignee differs from configured owner")
	}
	if !hasAcceptanceCriteria(row.Description) {
		p.Blockers = append(p.Blockers, "missing explicit acceptance criteria")
	}
	if row.Relations == nil || row.Relations.BlockedBy == nil {
		p.Blockers = append(p.Blockers, "blocking dependencies could not be verified")
	} else if len(row.Relations.BlockedBy) > 0 {
		p.Blockers = append(p.Blockers, "has blocking dependencies; confirm resolution before triage")
	}
	if len(p.Blockers) > 0 {
		return p, nil
	}
	var statuses []struct{ ID, Type, Name string }
	if err := readTriageTool(ctx, caller, "list_issue_statuses", map[string]any{"team": team}, &statuses); err != nil {
		return p, err
	}
	n := 0
	for _, s := range statuses {
		if s.Type == "unstarted" && strings.EqualFold(s.Name, "Todo") && s.ID != "" {
			p.TodoState = s.ID
			n++
		}
	}
	if n != 1 {
		p.TodoState = ""
		p.Blockers = append(p.Blockers, "no unique Todo status")
	}
	var cycles []struct {
		ID               string
		IsCurrent        bool
		StartsAt, EndsAt time.Time
	}
	if err := readTriageTool(ctx, caller, "list_cycles", map[string]any{"teamId": team, "type": "current"}, &cycles); err != nil {
		return p, err
	}
	n = 0
	for _, c := range cycles {
		if c.IsCurrent && c.ID != "" && !c.StartsAt.IsZero() && !now.Before(c.StartsAt) && now.Before(c.EndsAt) {
			p.Cycle = c.ID
			n++
		}
	}
	if n != 1 {
		p.Cycle = ""
		p.Blockers = append(p.Blockers, "no unique active cycle")
	} else if row.CycleID != "" && row.CycleID != p.Cycle {
		p.Blockers = append(p.Blockers, "issue is already assigned to a different cycle")
	}
	return p, nil
}

func readTriageTool(ctx context.Context, caller linearToolCaller, name string, args map[string]any, dest any) error {
	switch name {
	case "get_issue", "list_issue_statuses", "list_cycles":
	default:
		return fmt.Errorf("tool is not permitted in triage preview")
	}
	r, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return fmt.Errorf("Linear MCP %s: %w", name, err)
	}
	if r == nil || r.IsError {
		if isLinearNotFound(r) {
			return fmt.Errorf("Linear MCP %s: %w", name, errLinearIssueNotFound)
		}
		return fmt.Errorf("Linear MCP %s rejected the request", name)
	}
	var data []byte
	if r.StructuredContent != nil {
		data, err = json.Marshal(r.StructuredContent)
		if err != nil {
			return err
		}
	} else if len(r.Content) == 1 {
		if text, ok := r.Content[0].(*mcp.TextContent); ok {
			data = []byte(text.Text)
		}
	}
	if err := json.Unmarshal(data, dest); err != nil || string(data) == "null" {
		return fmt.Errorf("unexpected Linear MCP %s result", name)
	}
	return nil
}

func hasAcceptanceCriteria(description string) bool {
	inSection := false
	for _, line := range strings.Split(description, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			inSection = strings.EqualFold(strings.TrimSpace(strings.TrimLeft(line, "#")), "Acceptance criteria")
		} else if inSection {
			// Every Markdown unordered-list marker counts: editors (Linear's
			// own Markdown normalizer among them) rewrite "- " bullets to
			// "* " on save, so requiring the dash alone rejected criteria
			// that were present.
			if item, ok := cutListItem(line); ok && strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(item, "[ ]"), "[x]")) != "" {
				return true
			}
		}
	}
	return false
}

// cutListItem strips one unordered-list marker ("-", "*", "+") followed by
// a space, returning the item body.
func cutListItem(line string) (string, bool) {
	if len(line) >= 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && line[1] == ' ' {
		return line[2:], true
	}
	return "", false
}
