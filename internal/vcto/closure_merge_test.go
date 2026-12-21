package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMergedClosure(t *testing.T) {
	ctx := context.Background()
	clock := closureFixtureClock()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/sh
[ "$1 $2 $3 $4 $5" = 'pr view 7 -R demo/api' ] || exit 1
printf '%s\n' "$MERGE_FIXTURE"
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	raw, err := os.ReadFile(filepath.Join("testdata", "acceptance.json"))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"accepted": "closed", "uncertain": "journal claim retained", "already": "already_closed",
		"ambiguous": "uniquely link", "unrelated": "uniquely link", "stale": "issue revision differs",
		"preflight": "issue changed", "rollback": "live deployment", "cached": "live deployment",
		"failed check": "unsuccessful", "wrong SHA": "pinned merge SHA", "mixed": "bundle change",
		"late merge": "predate", "no run": "no acceptance run", "expired": "24-hour",
		"concurrent edit": "Done not submitted",
		"unauthorized":    "--authorize-merged-close", "missing review": "approved review",
	} {
		t.Run(name, func(t *testing.T) {
			var b acceptanceBundle
			if err := json.Unmarshal(raw, &b); err != nil {
				t.Fatal(err)
			}
			sha := b.Changes[0].Revision
			if name != "mixed" {
				b.Changes, b.Runs = b.Changes[:1], b.Runs[:1]
			}
			fixture := `{"number":7,"state":"MERGED","headRefOid":"` + strings.Repeat("c", 40) + `","headRefName":"dev/demo-42-fix","mergedAt":"2026-11-18T01:45:00Z","mergeCommit":{"oid":"` + sha + `"},"reviewDecision":"APPROVED","statusCheckRollup":[{"name":"CI","conclusion":"SUCCESS"}]}`
			t.Setenv("MERGE_FIXTURE", fixture)
			path := filepath.Join(t.TempDir(), "bundle.json")
			writeBundle := func() {
				data, err := json.Marshal(b)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			writeBundle()
			id := uuid.NewString()
			opts := ClosureOptions{Team: uuid.NewString(), Owner: uuid.NewString(), Issue: b.Issue, Repo: "demo/api", MergedPR: 7, MergeSHA: sha, BundlePath: path}
			live := DeploymentObservation{Target: b.Changes[0].Target, Revision: sha, At: clock()}
			opts.Observe = func(_ context.Context, target string) (DeploymentObservation, error) {
				if target != live.Target {
					t.Fatalf("unexpected target %s", target)
				}
				return live, nil
			}
			base := newClosureCallerFor(t, id, opts.Team, opts.Owner, "started", "In Review", nil)
			done := newClosureCallerFor(t, id, opts.Team, opts.Owner, "completed", "Done", nil)
			comments, saves := 0, 0
			completed := false
			caller := toolCall(func(ctx context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
				args := p.Arguments.(map[string]any)
				switch p.Name {
				case "get_issue":
					if completed || name == "concurrent edit" && comments > 0 {
						return done.CallTool(ctx, p)
					}
					if name == "preflight" && args["id"] == id {
						return done.CallTool(ctx, p)
					}
				case "save_comment":
					comments++
					if args["issueId"] != id || !strings.Contains(args["body"].(string), sha) {
						t.Fatalf("bad comment: %v", args)
					}
				case "save_issue":
					saves++
					if args["id"] != id || args["state"] != "done-id" || len(args) != 2 || comments != 1 {
						t.Fatalf("bad transition: %v", args)
					}
					if name == "uncertain" {
						return nil, errors.New("lost response")
					}
					completed = true
				}
				return base.CallTool(ctx, p)
			})
			preview, err := closeWithEvidence(ctx, nil, caller, opts, clock)
			if name == "mixed" {
				if err != nil || !blockerContains(preview.Blockers, want) || comments+saves != 0 {
					t.Fatalf("mixed: %+v %v", preview, err)
				}
				return
			}
			if err != nil || preview.State != "preview" || preview.FromState != "In Review" || preview.DoneState != "done-id" || preview.IssueUUID != id || preview.MergeSHA != sha || len(preview.Deployments) != 1 || comments+saves != 0 {
				t.Fatalf("preview: %+v %v", preview, err)
			}
			opts.Apply, opts.AuthorizeMergedClose, opts.ExpectedUpdatedAt = true, true, preview.ExpectedUpdatedAt
			switch name {
			case "ambiguous":
				fixture = strings.Replace(fixture, "demo-42", "demo-42-val-9", 1)
			case "unrelated":
				fixture = strings.Replace(fixture, "demo-42", "demo-43", 1)
			case "late merge":
				fixture = strings.Replace(fixture, "01:45", "01:51", 1)
			case "wrong SHA":
				fixture = strings.Replace(fixture, sha, strings.Repeat("b", 40), 1)
			case "missing review":
				fixture = strings.Replace(fixture, "APPROVED", "", 1)
			case "failed check":
				fixture = strings.Replace(fixture, `{"name":"CI","conclusion":"SUCCESS"}`, strings.Repeat(`{"name":"CI","conclusion":"SUCCESS"},`, maxReconcileEvidence)+`{"name":"late","conclusion":"FAILURE"}`, 1)
			case "already":
				completed = true
			case "unauthorized":
				opts.AuthorizeMergedClose = false
			case "stale":
				opts.ExpectedUpdatedAt = clock()
			case "rollback":
				live.Revision = strings.Repeat("b", 40)
			case "cached":
				live.At = clock().Add(-time.Minute)
			case "expired":
				b.Runs[0].Before.At = clock().Add(-25 * time.Hour)
			case "no run":
				b.Runs = b.Runs[:0]
			}
			writeBundle()
			t.Setenv("MERGE_FIXTURE", fixture)
			ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "ledger.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer ledger.Close()
			apply := func() (ClosureReport, error) { return closeWithEvidence(ctx, ledger, caller, opts, clock) }
			out, err := apply()
			switch name {
			case "concurrent edit":
				if err == nil || !strings.Contains(err.Error(), want) || comments != 1 || saves != 0 {
					t.Fatalf("concurrent edit: %+v %v comments=%d saves=%d", out, err, comments, saves)
				}
				return
			case "accepted", "uncertain":
				if name == "accepted" && (err != nil || out.State != want) || name == "uncertain" && (err == nil || !strings.Contains(err.Error(), want) || out.State != "uncertain") {
					t.Fatalf("apply: %+v %v", out, err)
				}
				replay, err := apply()
				if comments != 1 || saves != 1 || completed && (err != nil || replay.State != "already_closed") || !completed && (err == nil || !strings.Contains(err.Error(), "already attempted")) {
					t.Fatalf("replay: %+v %v comments=%d saves=%d", replay, err, comments, saves)
				}
				return
			case "already":
				if err != nil || out.State != want {
					t.Fatalf("already: %+v %v", out, err)
				}
			case "preflight", "stale", "unauthorized":
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("expected %s: %v", want, err)
				}
			default:
				if err != nil || out.State != "not_ready" || !blockerContains(out.Blockers, want) {
					t.Fatalf("expected %s: %+v %v", want, out, err)
				}
			}
			if comments+saves != 0 {
				t.Fatalf("unexpected writes: %d comments, %d saves", comments, saves)
			}
		})
	}
}
