package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLinearMCPHandshake(t *testing.T) {
	for _, writable := range []bool{true, false} {
		t.Run(fmt.Sprint(writable), func(t *testing.T) {
			server := mcp.NewServer(&mcp.Implementation{Name: "Linear fixture", Version: "1"}, nil)
			tools := []string{"list_issues"}
			if writable {
				tools = append(tools, "save_issue")
			}
			for _, name := range tools {
				server.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					t.Error("connect must not invoke tools")
					return &mcp.CallToolResult{}, nil
				})
			}
			h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
			httpServer := httptest.NewServer(h)
			defer httpServer.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got, err := inspectLinearMCP(ctx, httpServer.URL, &mcp.StreamableClientTransport{Endpoint: httpServer.URL, DisableStandaloneSSE: true})
			if !writable {
				if err == nil || !strings.Contains(err.Error(), "write tools") {
					t.Fatalf("expected read-only rejection: %v", err)
				}
				return
			}
			if err != nil || got.Auth != "oauth" || !slices.Equal(got.Tools, tools) {
				t.Fatalf("unexpected connection: %+v %v", got, err)
			}
		})
	}
	if _, err := ConnectLinearMCP(context.Background(), "../outside", io.Discard); err == nil {
		t.Fatal("expected invalid profile rejection")
	}
}

type toolCall func(context.Context, *mcp.CallToolParams) (*mcp.CallToolResult, error)

func (f toolCall) CallTool(ctx context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	return f(ctx, p)
}

func TestLinearMCPIssuePages(t *testing.T) {
	for _, mode := range []string{"complete", "error", "repeat", "moved", "missing completion"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
				calls++
				args := p.Arguments.(map[string]any)
				if p.Name != "list_issues" || args["team"] != "team-id" || args["includeSubTeams"] != false || (calls == 2 && args["cursor"] != "next") {
					t.Fatalf("unexpected request %s %#v", p.Name, args)
				}
				if mode == "error" && calls == 2 {
					return &mcp.CallToolResult{IsError: true}, nil
				}
				row := map[string]any{"id": "DEMO-42", "uuid": "stable", "title": "Work", "teamId": "team-id", "status": "In Review", "statusType": "started", "updatedAt": "2026-11-18T02:00:00Z"}
				if calls == 2 {
					row["id"], row["uuid"], row["status"], row["statusType"] = "DEMO-43", "other", "Shipped", "completed"
					if mode != "missing completion" {
						row["completedAt"] = "2026-11-18T01:59:00Z"
					}
					if mode == "moved" {
						row["teamId"] = "other-team"
					}
				}
				page := map[string]any{"issues": []any{row}, "hasNextPage": calls == 1 || mode == "repeat", "cursor": "next"}
				if calls == 2 {
					data, err := json.Marshal(page)
					if err != nil {
						t.Fatal(err)
					}
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
				}
				return &mcp.CallToolResult{StructuredContent: page}, nil
			})
			got, err := readLinearMCP(context.Background(), caller, "team-id")
			// The relations-fields request may be rejected once and retried
			// without it (blocker detail is best-effort); the fallback retry
			// adds at most one extra call before a genuine failure surfaces.
			if calls != 2 && calls != 3 {
				t.Fatalf("expected 2 or 3 calls, got %d", calls)
			}
			if mode != "complete" {
				if err == nil || got != nil {
					t.Fatalf("accepted partial scan: %+v %v", got, err)
				}
				return
			}
			if err != nil || len(got) != 2 || got[0].State != "in_review" || got[0].ID != "stable" || got[0].Identifier != "DEMO-42" || got[1].State != "done" || got[1].CompletedAt.IsZero() {
				t.Fatalf("unexpected issues: %+v %v", got, err)
			}
		})
	}
}

func TestLinearMCPStoresIssueMetadata(t *testing.T) {
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		args := p.Arguments.(map[string]any)
		fields, _ := args["fields"].([]string)
		if !slices.Contains(fields, "labels") || !slices.Contains(fields, "tags") || !slices.Contains(fields, "project") {
			t.Fatalf("field list dropped metadata: %#v", fields)
		}
		page := map[string]any{"issues": []any{map[string]any{
			"id": "VAL-9", "uuid": "stable", "title": "Work", "teamId": "team-id",
			"status": "In Review", "statusType": "started", "updatedAt": "2026-11-18T02:00:00Z",
			"priority": map[string]any{"value": 2, "name": "High"},
			"assignee": "Ada", "assigneeId": "11111111-1111-1111-1111-111111111111",
			"projectId": "22222222-2222-2222-2222-222222222222",
			"project":   map[string]any{"name": "Claims"},
			"cycle":     map[string]any{"id": "33333333-3333-3333-3333-333333333333", "number": 12},
			"labels":    []any{map[string]any{"name": "bug"}},
			"tags":      map[string]any{"nodes": []any{map[string]any{"name": "customer"}}},
		}}, "hasNextPage": false, "cursor": ""}
		return &mcp.CallToolResult{StructuredContent: page}, nil
	})
	got, err := readLinearMCP(context.Background(), caller, "team-id")
	if err != nil || len(got) != 1 {
		t.Fatalf("read: %+v %v", got, err)
	}
	row := got[0]
	if row.Priority == nil || *row.Priority != 2 || row.PriorityName != "High" {
		t.Fatalf("priority: %+v %q", row.Priority, row.PriorityName)
	}
	if row.Assignee == nil || row.Assignee.Name != "Ada" || row.Assignee.ID != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("assignee: %+v", row.Assignee)
	}
	if row.Project == nil || row.Project.Name != "Claims" || row.Project.ID != "22222222-2222-2222-2222-222222222222" {
		t.Fatalf("project: %+v", row.Project)
	}
	if row.Cycle == nil || row.Cycle.Name != "Cycle 12" {
		t.Fatalf("cycle: %+v", row.Cycle)
	}
	if len(row.Labels) != 1 || row.Labels[0].Name != "bug" || len(row.Tags) != 1 || row.Tags[0].Name != "customer" {
		t.Fatalf("labels/tags: %+v %+v", row.Labels, row.Tags)
	}
}

func TestLinearMCPDropsRejectedTagsField(t *testing.T) {
	calls := 0
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		calls++
		args := p.Arguments.(map[string]any)
		fields, _ := args["fields"].([]string)
		if calls == 1 {
			if !slices.Contains(fields, "tags") {
				t.Fatalf("first request should ask for tags: %#v", fields)
			}
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "unknown field tags"}}}, nil
		}
		if slices.Contains(fields, "tags") || !slices.Contains(fields, "labels") {
			t.Fatalf("retry field list: %#v", fields)
		}
		page := map[string]any{"issues": []any{map[string]any{
			"id": "VAL-9", "uuid": "stable", "title": "Work", "teamId": "team-id",
			"status": "Todo", "statusType": "unstarted", "updatedAt": "2026-11-18T02:00:00Z",
			"labels": []any{"bug"},
		}}, "hasNextPage": false}
		return &mcp.CallToolResult{StructuredContent: page}, nil
	})
	got, err := readLinearMCP(context.Background(), caller, "team-id")
	if err != nil || calls != 2 || len(got) != 1 || len(got[0].Labels) != 1 || got[0].Labels[0].Name != "bug" {
		t.Fatalf("fallback: calls=%d %+v %v", calls, got, err)
	}
}

func TestAugmentProcessPATHFindsGH(t *testing.T) {
	if _, err := os.Stat("/opt/homebrew/bin/gh"); err != nil {
		t.Skip("gh is not in Homebrew")
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	AugmentProcessPATH()
	got, err := exec.LookPath("gh")
	if err != nil || got != "/opt/homebrew/bin/gh" {
		t.Fatalf("gh: %q %v", got, err)
	}
}

func TestMCPRemoteLogFilterDropsBridgeTrace(t *testing.T) {
	var buf strings.Builder
	f := newMCPRemoteLogFilter(&buf)
	_, _ = io.WriteString(f, "[35469] Using transport strategy: http-only\n")
	_, _ = io.WriteString(f, "{\n  \"jsonrpc\": \"2.0\"\n}\n")
	_, _ = io.WriteString(f, "GitHub sample/app: gh read failed: exec: \"gh\": executable file not found in $PATH\n")
	if strings.Contains(buf.String(), "jsonrpc") || strings.Contains(buf.String(), "transport strategy") {
		t.Fatalf("trace leaked: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "gh read failed") {
		t.Fatalf("error dropped: %s", buf.String())
	}
}

func TestFindNpxOutsideDockPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX install locations")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	// An empty PATH directory guarantees the LookPath miss this test is
	// about; /usr/bin:/bin is not empty on every host (some ship npx there).
	emptyPath := t.TempDir()
	t.Setenv("PATH", emptyPath)
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	npx := filepath.Join(dir, "npx")
	if err := os.WriteFile(npx, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := findNpx()
	if err != nil || got != npx {
		t.Fatalf("findNpx: %q %v", got, err)
	}
	if path := pathWithDir(emptyPath, dir); path != dir+string(os.PathListSeparator)+emptyPath {
		t.Fatalf("path: %s", path)
	}
}

func TestIsHeadless(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if isHeadless() {
			t.Fatal("gui platforms always report non-headless")
		}
		return
	}
	if !isHeadless() {
		t.Fatal("no display vars should read headless")
	}
	t.Setenv("DISPLAY", ":0")
	if isHeadless() {
		t.Fatal("DISPLAY set should not read headless")
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	if isHeadless() {
		t.Fatal("WAYLAND_DISPLAY set should not read headless")
	}
}

func TestLinearToolsAdvertiseReadWriteAcceptsBothGenerations(t *testing.T) {
	cases := []struct {
		tools []string
		want  bool
	}{
		{[]string{"list_issues", "save_issue"}, true},
		{[]string{"ListIssues", "CreateIssue"}, true},
		{[]string{"ListIssues", "UpdateIssue"}, true},
		{[]string{"list_issues", "UpdateIssue"}, true},
		{[]string{"ListIssues"}, false},
		{[]string{"save_issue"}, false},
		{[]string{"ListIssueLabels", "CreateIssueLabel"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := linearToolsAdvertiseReadWrite(c.tools); got != c.want {
			t.Fatalf("tools %v: got %v, want %v", c.tools, got, c.want)
		}
	}
}
