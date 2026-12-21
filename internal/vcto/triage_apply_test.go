package vcto

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestApplyTriage(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000006"
	now := time.Date(2026, 11, 18, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, wantErr                    string
		stale, changed, partial, timeout bool
		saves                            int32
	}{
		{name: "verified", saves: 1},
		{name: "uncertain response confirmed by readback", timeout: true, saves: 1},
		{name: "stale preview", stale: true, wantErr: "differs from the preview"},
		{name: "changed at preflight", changed: true, wantErr: "changed before updating"},
		{name: "partial write cannot be verified", partial: true, saves: 1, wantErr: "could not be verified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			l, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			var saves, reads atomic.Int32
			caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
				args := p.Arguments.(map[string]any)
				switch p.Name {
				case "save_issue":
					if len(args) != 5 || args["id"] != id || args["priority"] != 1 || args["assignee"] != "owner" || args["state"] != "todo" || args["cycle"] != "cycle" {
						t.Errorf("unexpected update: %v", args)
					}
					saves.Add(1)
					if tc.timeout {
						return nil, errors.New("transport closed")
					}
					return &mcp.CallToolResult{}, nil
				case "get_issue":
					if args["id"] == id {
						cycle := "cycle"
						if tc.partial {
							cycle = "old"
						}
						return &mcp.CallToolResult{StructuredContent: map[string]any{"id": "VAL-42", "uuid": id, "teamId": "team", "status": "Todo", "statusType": "unstarted", "assigneeId": "owner", "cycleId": cycle, "priority": "Urgent"}}, nil
					}
					at := now
					if reads.Add(1) > 1 && tc.changed {
						at = now.Add(time.Second)
					}
					return &mcp.CallToolResult{StructuredContent: map[string]any{"id": "VAL-42", "uuid": id, "teamId": "team", "statusType": "triage", "description": "## Acceptance criteria\n- Tests pass", "updatedAt": at, "relations": map[string]any{"blockedBy": []string{}}}}, nil
				case "list_cycles":
					return &mcp.CallToolResult{StructuredContent: []map[string]any{{"id": "cycle", "isCurrent": true, "startsAt": now.Add(-time.Hour), "endsAt": now.Add(time.Hour)}}}, nil
				case "list_issue_statuses":
					return &mcp.CallToolResult{StructuredContent: []map[string]string{{"id": "todo", "type": "unstarted", "name": "Todo"}}}, nil
				default:
					t.Errorf("unexpected tool %s", p.Name)
					return nil, errors.New("unexpected tool")
				}
			})
			expected := now
			if tc.stale {
				expected = now.Add(-time.Second)
			}
			run := func(repo string) error {
				_, err := applyTriage(ctx, l, caller, "VAL-42", "team", repo, "owner", expected, func() time.Time { return now })
				return err
			}
			if tc.name == "verified" {
				var wg sync.WaitGroup
				var verified atomic.Int32
				for _, repo := range []string{"demo/api", "demo/web"} {
					wg.Go(func() {
						err := run(repo)
						if err == nil {
							verified.Add(1)
						} else if !strings.Contains(err.Error(), "already been attempted") {
							t.Errorf("unexpected concurrent result: %v", err)
						}
					})
				}
				wg.Wait()
				if verified.Load() != 1 {
					t.Fatalf("wanted one verified update, got %d", verified.Load())
				}
			} else {
				err = run("demo/api")
				if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
					t.Fatalf("unexpected apply result: %v", err)
				}
				if tc.partial {
					if err := run("demo/web"); err == nil || !strings.Contains(err.Error(), "already been attempted") {
						t.Fatalf("uncertain write was not retained: %v", err)
					}
				}
			}
			if saves.Load() != tc.saves {
				t.Fatalf("got %d writes, want %d", saves.Load(), tc.saves)
			}
		})
	}
}
