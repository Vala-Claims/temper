package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// OpenLinearMCPReader shares one OAuth session across all enrolled teams and only lists issues.
func OpenLinearMCPReader(ctx context.Context, profile string, stderr io.Writer) (func(context.Context, string) ([]ObservedIssue, error), func() error, error) {
	transport, err := linearMCPTransport(ctx, profile, stderr)
	if err != nil {
		return nil, nil, err
	}
	session, err := openLinearMCPSession(ctx, transport)
	if err != nil {
		return nil, nil, err
	}
	return func(ctx context.Context, team string) ([]ObservedIssue, error) {
		return readLinearMCP(ctx, session, team)
	}, session.Close, nil
}

type linearToolCaller interface {
	CallTool(context.Context, *mcp.CallToolParams) (*mcp.CallToolResult, error)
}

// Field tiers, richest first. A server that rejects an unknown name (tags
// is not a separate Linear concept on every MCP build) drops one tier and
// retries the same page. Relations-only is the previous read. No field list
// is the last resort.
var (
	linearIssueFieldsRich = []string{
		"id", "uuid", "title", "teamId", "status", "statusType", "createdAt", "updatedAt", "completedAt", "relations",
		"priority", "assignee", "assigneeId", "project", "projectId", "labels", "tags", "cycle", "cycleId",
	}
	linearIssueFieldsNoTags = []string{
		"id", "uuid", "title", "teamId", "status", "statusType", "createdAt", "updatedAt", "completedAt", "relations",
		"priority", "assignee", "assigneeId", "project", "projectId", "labels", "cycle", "cycleId",
	}
	linearIssueFieldsRelations = []string{
		"id", "uuid", "title", "teamId", "status", "statusType", "createdAt", "updatedAt", "completedAt", "relations",
	}
)

func readLinearMCP(ctx context.Context, caller linearToolCaller, team string) ([]ObservedIssue, error) {
	var rows []ObservedIssue
	cursor := ""
	seen := make(map[string]bool)
	fieldTier := 0
	for range 500 {
		args := map[string]any{"team": team, "limit": 100, "orderBy": "createdAt", "includeArchived": false, "includeSubTeams": false}
		switch fieldTier {
		case 0:
			args["fields"] = linearIssueFieldsRich
		case 1:
			args["fields"] = linearIssueFieldsNoTags
		case 2:
			args["fields"] = linearIssueFieldsRelations
		}
		if cursor != "" {
			args["cursor"] = cursor
		}
		result, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: "list_issues", Arguments: args})
		if err != nil {
			if fieldTier < 3 && isFieldsRejected(err) {
				fieldTier++
				continue
			}
			return nil, fmt.Errorf("Linear MCP list_issues: %w", err)
		}
		if result == nil || result.IsError {
			if fieldTier < 3 && fieldsRejectedResult(result) {
				fieldTier++
				continue
			}
			return nil, fmt.Errorf("Linear MCP list_issues rejected the request; check team UUID and workspace permissions")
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
		var page struct {
			Issues []struct {
				ID          string          `json:"id"`
				UUID        string          `json:"uuid"`
				Title       string          `json:"title"`
				TeamID      string          `json:"teamId"`
				Status      string          `json:"status"`
				StatusType  string          `json:"statusType"`
				CreatedAt   time.Time       `json:"createdAt"`
				UpdatedAt   time.Time       `json:"updatedAt"`
				CompletedAt time.Time       `json:"completedAt"`
				Priority    json.RawMessage `json:"priority"`
				Assignee    json.RawMessage `json:"assignee"`
				AssigneeID  string          `json:"assigneeId"`
				Project     json.RawMessage `json:"project"`
				ProjectID   string          `json:"projectId"`
				Cycle       json.RawMessage `json:"cycle"`
				CycleID     string          `json:"cycleId"`
				Labels      json.RawMessage `json:"labels"`
				Tags        json.RawMessage `json:"tags"`
				Relations   *struct {
					BlockedBy []struct {
						ID   string `json:"id"`
						UUID string `json:"uuid"`
					} `json:"blockedBy"`
				} `json:"relations"`
			} `json:"issues"`
			HasNextPage *bool  `json:"hasNextPage"`
			Cursor      string `json:"cursor"`
		}
		if json.Unmarshal(raw, &page) != nil || page.Issues == nil || page.HasNextPage == nil {
			return nil, fmt.Errorf("invalid Linear MCP issue page")
		}
		for _, row := range page.Issues {
			if row.TeamID != team || row.UUID == "" || row.ID == "" || row.StatusType == "" || row.UpdatedAt.IsZero() {
				return nil, fmt.Errorf("incomplete or out-of-scope Linear MCP issue")
			}
			state := linearState(row.StatusType, row.Status)
			if state == "done" && row.CompletedAt.IsZero() {
				return nil, fmt.Errorf("completed Linear MCP issue has no completedAt")
			}
			// Blockers are identifiers when Linear provides them, falling
			// back to the UUID; reconciliation resolves them against the
			// observed team set and leaves unresolvable references alone.
			var blockedBy []string
			if row.Relations != nil {
				for _, b := range row.Relations.BlockedBy {
					if ref := b.ID; ref != "" {
						blockedBy = append(blockedBy, ref)
					} else if ref := b.UUID; ref != "" {
						blockedBy = append(blockedBy, ref)
					}
				}
			}
			priority, priorityName := decodeLinearPriority(row.Priority)
			rows = append(rows, ObservedIssue{
				ID: row.UUID, Identifier: row.ID, Team: team, Title: row.Title, State: state,
				CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, CompletedAt: row.CompletedAt, BlockedBy: blockedBy,
				Priority: priority, PriorityName: priorityName,
				Assignee: decodeLinearAnchor(row.Assignee, row.AssigneeID),
				Project:  decodeLinearAnchor(row.Project, row.ProjectID),
				Cycle:    decodeLinearAnchor(row.Cycle, row.CycleID),
				Labels:   decodeLinearAnchors(row.Labels),
				Tags:     decodeLinearAnchors(row.Tags),
			})
		}
		if !*page.HasNextPage {
			return rows, nil
		}
		if page.Cursor == "" || seen[page.Cursor] {
			return nil, fmt.Errorf("Linear MCP pagination did not advance")
		}
		cursor = page.Cursor
		seen[cursor] = true
	}
	return nil, fmt.Errorf("Linear MCP pagination exceeded the scan limit")
}

func decodeLinearPriority(raw json.RawMessage) (*int, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ""
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return &n, linearPriorityName(n)
	}
	var obj struct {
		Value int    `json:"value"`
		Name  string `json:"name"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return nil, ""
	}
	v := obj.Value
	name := strings.TrimSpace(obj.Name)
	if name == "" {
		name = linearPriorityName(v)
	}
	return &v, name
}

func linearPriorityName(v int) string {
	switch v {
	case 1:
		return "Urgent"
	case 2:
		return "High"
	case 3:
		return "Medium"
	case 4:
		return "Low"
	default:
		return ""
	}
}

func decodeLinearAnchor(raw json.RawMessage, idFallback string) *IssueAnchor {
	anchor := decodeLinearAnchorValue(raw)
	if anchor == nil && strings.TrimSpace(idFallback) != "" {
		return &IssueAnchor{ID: strings.TrimSpace(idFallback)}
	}
	if anchor != nil && anchor.ID == "" && strings.TrimSpace(idFallback) != "" {
		anchor.ID = strings.TrimSpace(idFallback)
	}
	return anchor
}

func decodeLinearAnchorValue(raw json.RawMessage) *IssueAnchor {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		if looksLikeUUID(text) {
			return &IssueAnchor{ID: text}
		}
		return &IssueAnchor{Name: text}
	}
	var obj struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Title  string `json:"title"`
		Number *int   `json:"number"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	name := strings.TrimSpace(obj.Name)
	if name == "" {
		name = strings.TrimSpace(obj.Title)
	}
	if name == "" && obj.Number != nil {
		name = fmt.Sprintf("Cycle %d", *obj.Number)
	}
	if strings.TrimSpace(obj.ID) == "" && name == "" {
		return nil
	}
	return &IssueAnchor{ID: strings.TrimSpace(obj.ID), Name: name}
}

func decodeLinearAnchors(raw json.RawMessage) []IssueAnchor {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var wrapped struct {
		Nodes []json.RawMessage `json:"nodes"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Nodes != nil {
		return anchorsFromRaw(wrapped.Nodes)
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return anchorsFromRaw(list)
}

func anchorsFromRaw(list []json.RawMessage) []IssueAnchor {
	var out []IssueAnchor
	for _, item := range list {
		if anchor := decodeLinearAnchorValue(item); anchor != nil {
			out = append(out, *anchor)
		}
	}
	return out
}

func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
				return false
			}
		}
	}
	return true
}

func linearState(kind, name string) string {
	switch kind {
	case "completed":
		return "done"
	case "canceled":
		return "canceled"
	case "triage":
		return "triage"
	case "backlog":
		return "backlog"
	case "unstarted":
		return "todo"
	case "started":
		if strings.EqualFold(strings.TrimSpace(name), "In Review") {
			return "in_review"
		}
		return "in_progress"
	default:
		return "other"
	}
}

// isFieldsRejected reports whether an error indicates the explicit field
// list itself was refused (unknown argument, unsupported field, similar),
// as opposed to a real transport or permission failure. Matching is
// deliberately narrow: only a field-shaped rejection triggers the fallback
// retry, everything else surfaces to the operator.
func isFieldsRejected(err error) bool {
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "field") && !strings.Contains(msg, "argument") {
		return false
	}
	return strings.Contains(msg, "unknown") || strings.Contains(msg, "unsupported") ||
		strings.Contains(msg, "invalid") || strings.Contains(msg, "not allowed") ||
		strings.Contains(msg, "unrecognized") || strings.Contains(msg, "unexpected")
}

// fieldsRejectedResult applies the same field-shaped test to an IsError
// result carrying a message.
func fieldsRejectedResult(r *mcp.CallToolResult) bool {
	if r == nil || !r.IsError {
		return false
	}
	var text strings.Builder
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			text.WriteString(t.Text)
			text.WriteString(" ")
		}
	}
	return isFieldsRejected(errors.New(text.String()))
}
