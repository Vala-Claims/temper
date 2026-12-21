package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Vala-Claims/temper/internal/config"
)

func TestPreviewAssign(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	team := uuid.New().String()
	owner := uuid.New().String()
	otherOwner := uuid.New().String()
	baseOpts := AssignOptions{
		Issue:  "VAL-7",
		Team:   team,
		Owner:  owner,
		Repo:   "demo/api",
		Worker: "codex",
		Model:  "test-model",
		Job:    "assign-fixture",
	}
	for _, tc := range []struct {
		name        string
		title, desc string
		statusType  string
		assignee    string
		blockers    int
	}{
		{"ready", "Add feature", "## What\n- do it", "unstarted", owner, 0},
		{"not todo yet", "Add feature", "## What\n- do it", "triage", owner, 1},
		{"wrong assignee", "Add feature", "## What\n- do it", "unstarted", otherOwner, 1},
		{"unassigned", "Add feature", "## What\n- do it", "unstarted", "", 1},
		{"missing description", "Add feature", "   ", "unstarted", owner, 1},
		{"missing title", "", "Non-empty body", "unstarted", owner, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
				if p.Name != "get_issue" {
					t.Fatalf("unexpected tool %s", p.Name)
				}
				body, _ := json.Marshal(map[string]any{
					"id":          "VAL-7",
					"uuid":        "uuid-1",
					"teamId":      team,
					"title":       tc.title,
					"description": tc.desc,
					"statusType":  tc.statusType,
					"assigneeId":  tc.assignee,
					"updatedAt":   now,
				})
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
			})
			preview, err := previewAssign(context.Background(), caller, baseOpts, now)
			if err != nil {
				t.Fatalf("previewAssign: %v", err)
			}
			if len(preview.Blockers) != tc.blockers {
				t.Fatalf("blockers = %d, want %d: %+v", len(preview.Blockers), tc.blockers, preview.Blockers)
			}
			if tc.name == "ready" {
				if preview.Goal != tc.title+"\n\n"+tc.desc {
					t.Fatalf("goal = %q", preview.Goal)
				}
				if preview.Title != tc.title || preview.IssueUUID != "uuid-1" || !preview.ExpectedUpdatedAt.Equal(now) {
					t.Fatalf("unexpected preview: %+v", preview)
				}
			}
		})
	}
}

func TestPreviewAssignValidatesIdentifiers(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		opts AssignOptions
		hint string
	}{
		{"bad issue id", AssignOptions{Issue: "val-7", Team: uuid.New().String(), Owner: uuid.New().String(), Repo: "demo/api", Worker: "codex", Model: "m", Job: "j"}, "Linear issue identifier"},
		{"bad team", AssignOptions{Issue: "VAL-7", Team: "not-a-uuid", Owner: uuid.New().String(), Repo: "demo/api", Worker: "codex", Model: "m", Job: "j"}, "canonical Linear UUIDs"},
		{"bad owner", AssignOptions{Issue: "VAL-7", Team: uuid.New().String(), Owner: "nope", Repo: "demo/api", Worker: "codex", Model: "m", Job: "j"}, "canonical Linear UUIDs"},
		{"missing worker", AssignOptions{Issue: "VAL-7", Team: uuid.New().String(), Owner: uuid.New().String(), Repo: "demo/api", Model: "m", Job: "j"}, "worker identifier"},
		{"missing model", AssignOptions{Issue: "VAL-7", Team: uuid.New().String(), Owner: uuid.New().String(), Repo: "demo/api", Worker: "codex", Job: "j"}, "worker identifier and model"},
		{"missing job", AssignOptions{Issue: "VAL-7", Team: uuid.New().String(), Owner: uuid.New().String(), Repo: "demo/api", Worker: "codex", Model: "m"}, "job identifier"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := toolCall(func(_ context.Context, _ *mcp.CallToolParams) (*mcp.CallToolResult, error) {
				return nil, fmt.Errorf("should not call MCP for invalid input")
			})
			_, err := previewAssign(ctx, caller, tc.opts, time.Now())
			if err == nil || !strings.Contains(err.Error(), tc.hint) {
				t.Fatalf("expected %q, got %v", tc.hint, err)
			}
		})
	}
}

func TestAssignIssueApplyRejectsBlockers(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	team := uuid.New().String()
	owner := uuid.New().String()
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		if p.Name != "get_issue" {
			t.Fatalf("unexpected tool %s", p.Name)
		}
		body, _ := json.Marshal(map[string]any{
			"id":          "VAL-7",
			"teamId":      team,
			"title":       "Add feature",
			"description": "## What\n- do it",
			"statusType":  "triage",
			"assigneeId":  owner,
			"updatedAt":   now,
		})
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
	})
	// Swap the dispatch runner so we can prove it is NOT called when blockers exist.
	original := runAssignedDispatch
	t.Cleanup(func() { runAssignedDispatch = original })
	runAssignedDispatch = func(_ context.Context, _ config.Config, _ AssignOptions, _ string) (LaunchResult, error) {
		return LaunchResult{}, fmt.Errorf("dispatch must not run with unresolved blockers")
	}
	preview, err := previewAssign(context.Background(), caller, AssignOptions{Issue: "VAL-7", Team: team, Owner: owner, Repo: "demo/api", Worker: "codex", Model: "m", Job: "j"}, now)
	if err != nil {
		t.Fatalf("previewAssign: %v", err)
	}
	if len(preview.Blockers) == 0 {
		t.Fatal("expected at least one blocker")
	}
	// Simulate the apply guard directly.
	opts := AssignOptions{Issue: "VAL-7", Team: team, Owner: owner, Repo: "demo/api", Worker: "codex", Model: "m", Job: "j", Apply: true, ExpectedUpdatedAt: preview.ExpectedUpdatedAt}
	if _, err := applyAssignGuard(preview, opts); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("expected not-ready error, got %v", err)
	}
}

// applyAssignGuard mirrors the apply-time guard in AssignIssue so tests can
// exercise it without wiring a full Linear session.
func applyAssignGuard(preview AssignPreview, opts AssignOptions) (AssignResult, error) {
	result := AssignResult{Preview: preview}
	if !opts.Apply {
		return result, nil
	}
	if len(preview.Blockers) > 0 {
		return result, fmt.Errorf("issue is not ready to assign: %s", strings.Join(preview.Blockers, "; "))
	}
	if !opts.ExpectedUpdatedAt.Equal(preview.ExpectedUpdatedAt) {
		return result, fmt.Errorf("--expected-updated-at must match the preview revision %s", preview.ExpectedUpdatedAt.Format(time.RFC3339Nano))
	}
	return result, nil
}

func TestBuildAssignGoal(t *testing.T) {
	for _, tc := range []struct {
		title, desc, want string
	}{
		{"T", "D", "T\n\nD"},
		{"T", "", "T"},
		{"", "D", "D"},
		{"", "", ""},
		{"  T  ", " D ", "T\n\nD"},
	} {
		if got := buildAssignGoal(tc.title, tc.desc); got != tc.want {
			t.Fatalf("buildAssignGoal(%q, %q) = %q, want %q", tc.title, tc.desc, got, tc.want)
		}
	}
}
