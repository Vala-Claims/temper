package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Match the DEMO-42 bundle checked in under testdata/acceptance.json.
const testdataBundleIssue = "DEMO-42"

func closureFixtureClock() func() time.Time {
	// Position the clock so the 2026-11-18 observations in the fixture bundle
	// are within the 24-hour acceptance window.
	return func() time.Time { return time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC) }
}

func newClosureCaller(t *testing.T, teamUUID, ownerUUID string, statusType, statusName string, recordSaves *[]any) linearToolCaller {
	return newClosureCallerFor(t, uuid.NewString(), teamUUID, ownerUUID, statusType, statusName, recordSaves)
}

// newClosureCallerFor pins the issue UUID so tests can pre-compute the
// closure marker (evidenceCommentMarker) for idempotency scenarios.
func newClosureCallerFor(t *testing.T, issueUUID, teamUUID, ownerUUID string, statusType, statusName string, recordSaves *[]any) linearToolCaller {
	revision := time.Date(2026, 11, 18, 1, 55, 0, 0, time.UTC)
	var postedComments []string
	return toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		switch p.Name {
		case "get_issue":
			if _, ok := p.Arguments.(map[string]any)["fields"]; !ok {
				t.Fatalf("get_issue missing fields")
			}
			body, _ := json.Marshal(map[string]any{
				"id":         testdataBundleIssue,
				"uuid":       issueUUID,
				"teamId":     teamUUID,
				"status":     statusName,
				"statusType": statusType,
				"assigneeId": ownerUUID,
				"updatedAt":  revision,
			})
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
		case "list_issue_statuses":
			body := []byte(`[{"id":"done-id","type":"completed","name":"Done"},{"id":"review-id","type":"started","name":"In Review"}]`)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
		case "save_comment":
			args := p.Arguments.(map[string]any)
			body, _ := json.Marshal(map[string]any{
				"comments": []map[string]any{{"id": "c1", "body": args["body"]}},
			})
			postedComments = append(postedComments, fmt.Sprint(args["body"]))
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
		case "list_comments":
			items := []map[string]any{}
			for i, b := range postedComments {
				items = append(items, map[string]any{"id": fmt.Sprintf("c%d", i+1), "body": b})
			}
			body, _ := json.Marshal(map[string]any{"comments": items})
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
		case "save_issue":
			if recordSaves != nil {
				*recordSaves = append(*recordSaves, p.Arguments)
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"ok":true}`}}}, nil
		}
		t.Fatalf("unexpected tool: %s", p.Name)
		return nil, nil
	})
}

func TestCloseWithEvidencePreview(t *testing.T) {
	team := uuid.NewString()
	owner := uuid.NewString()
	caller := newClosureCaller(t, team, owner, "started", "In Review", nil)
	opts := ClosureOptions{Issue: testdataBundleIssue, Team: team, Owner: owner, Repo: "demo/api", BundlePath: filepath.Join("testdata", "acceptance.json")}
	report, err := closeWithEvidence(context.Background(), nil, caller, opts, closureFixtureClock())
	if err != nil {
		t.Fatalf("closeWithEvidence: %v", err)
	}
	if report.State != "preview" || len(report.Blockers) != 0 || report.DoneState != "done-id" {
		t.Fatalf("unexpected preview: %+v", report)
	}
	if report.EvidenceSummary == "" || report.ExpectedUpdatedAt.IsZero() {
		t.Fatalf("missing summary or revision: %+v", report)
	}
}

func TestCloseWithEvidenceAlreadyClosed(t *testing.T) {
	team := uuid.NewString()
	owner := uuid.NewString()
	caller := newClosureCaller(t, team, owner, "completed", "Done", nil)
	opts := ClosureOptions{Issue: testdataBundleIssue, Team: team, Owner: owner, Repo: "demo/api", BundlePath: filepath.Join("testdata", "acceptance.json")}
	report, err := closeWithEvidence(context.Background(), nil, caller, opts, closureFixtureClock())
	if err != nil {
		t.Fatalf("closeWithEvidence: %v", err)
	}
	if report.State != "already_closed" {
		t.Fatalf("expected already_closed, got %s", report.State)
	}
}

func TestCloseWithEvidenceNotInReview(t *testing.T) {
	team := uuid.NewString()
	owner := uuid.NewString()
	caller := newClosureCaller(t, team, owner, "started", "In Progress", nil)
	opts := ClosureOptions{Issue: testdataBundleIssue, Team: team, Owner: owner, Repo: "demo/api", BundlePath: filepath.Join("testdata", "acceptance.json")}
	report, err := closeWithEvidence(context.Background(), nil, caller, opts, closureFixtureClock())
	if err != nil {
		t.Fatalf("closeWithEvidence: %v", err)
	}
	if report.State != "not_ready" || !blockerContains(report.Blockers, "In Review") {
		t.Fatalf("expected not_ready with In Review blocker, got %+v", report)
	}
}

func TestCloseWithEvidenceMismatchedIssue(t *testing.T) {
	team := uuid.NewString()
	owner := uuid.NewString()
	caller := toolCall(func(_ context.Context, _ *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		t.Fatalf("Linear should not be contacted when the bundle issue does not match")
		return nil, nil
	})
	opts := ClosureOptions{Issue: "VAL-99", Team: team, Owner: owner, Repo: "demo/api", BundlePath: filepath.Join("testdata", "acceptance.json")}
	_, err := closeWithEvidence(context.Background(), nil, caller, opts, closureFixtureClock())
	if err == nil || !strings.Contains(err.Error(), "bundle is for issue") {
		t.Fatalf("expected issue-mismatch error, got %v", err)
	}
}

func TestCloseWithEvidenceApply(t *testing.T) {
	team := uuid.NewString()
	owner := uuid.NewString()
	var saves []any
	base := newClosureCaller(t, team, owner, "started", "In Review", nil)
	saved := false
	wrapped := toolCall(func(ctx context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		if p.Name == "save_issue" {
			arg, ok := p.Arguments.(map[string]any)
			if !ok || arg["state"] != "done-id" {
				t.Fatalf("expected save_issue state=done-id, got %+v", p.Arguments)
			}
			saves = append(saves, arg)
			saved = true
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"ok":true}`}}}, nil
		}
		res, err := base.CallTool(ctx, p)
		if err != nil {
			return res, err
		}
		// Once save_issue has run, the verification read-back must observe
		// the issue as completed.
		if saved && p.Name == "get_issue" && len(res.Content) == 1 {
			text := res.Content[0].(*mcp.TextContent).Text
			text = strings.ReplaceAll(text, `"statusType":"started"`, `"statusType":"completed"`)
			text = strings.ReplaceAll(text, `"status":"In Review"`, `"status":"Done"`)
			res = &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
		}
		return res, err
	})
	ledger, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "closure.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	// Peek the preview to recover ExpectedUpdatedAt.
	preview, err := closeWithEvidence(context.Background(), nil, base, ClosureOptions{Issue: testdataBundleIssue, Team: team, Owner: owner, Repo: "demo/api", BundlePath: filepath.Join("testdata", "acceptance.json")}, closureFixtureClock())
	if err != nil || preview.ExpectedUpdatedAt.IsZero() {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	opts := ClosureOptions{Issue: testdataBundleIssue, Team: team, Owner: owner, Repo: "demo/api", BundlePath: filepath.Join("testdata", "acceptance.json"), Apply: true, ExpectedUpdatedAt: preview.ExpectedUpdatedAt}
	report, err := closeWithEvidence(context.Background(), ledger, wrapped, opts, closureFixtureClock())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if report.State != "closed" || len(saves) == 0 {
		t.Fatalf("expected closed with save, got %+v (saves=%d)", report, len(saves))
	}
}

func TestCloseWithEvidenceApplyRejectsStaleRevision(t *testing.T) {
	team := uuid.NewString()
	owner := uuid.NewString()
	caller := newClosureCaller(t, team, owner, "started", "In Review", nil)
	ledger, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "closure.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	opts := ClosureOptions{Issue: testdataBundleIssue, Team: team, Owner: owner, Repo: "demo/api", BundlePath: filepath.Join("testdata", "acceptance.json"), Apply: true, ExpectedUpdatedAt: time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC)}
	_, err = closeWithEvidence(context.Background(), ledger, caller, opts, closureFixtureClock())
	if err == nil || !strings.Contains(err.Error(), "issue revision differs") {
		t.Fatalf("expected stale-revision error, got %v", err)
	}
}

func blockerContains(blockers []string, needle string) bool {
	for _, b := range blockers {
		if strings.Contains(b, needle) {
			return true
		}
	}
	return false
}

// TestSummarizeEvidence documents the shape of the bundle summary string.
func TestSummarizeEvidence(t *testing.T) {
	good := summarizeEvidence(AcceptanceReport{Issue: "X-1", EvidenceComplete: true})
	bad := summarizeEvidence(AcceptanceReport{Issue: "X-1", Blockers: []string{"a", "b"}})
	if !strings.Contains(good, "verified") || !strings.Contains(bad, "2 blocker") {
		t.Fatalf("unexpected summaries: %q / %q", good, bad)
	}
	// Silence unused test helper if the test suite is pruned.
	_ = fmt.Sprintf
}

// commentFlow scripts the comment-related tools around a real
// closeWithEvidence apply and records tool-call ORDER, so tests can assert
// the comment lands before the Done transition (plan: "post and verify an
// idempotent Linear comment before Done").
type commentFlow struct {
	team, owner string
	// saveCommentErr makes save_comment return an MCP error.
	saveCommentErr error
	// dropAfterWrite acks save_comment but never returns it from
	// list_comments (simulates a dropped/delayed write).
	dropAfterWrite bool
	// preExisting is a comment body already on the issue (idempotent retry).
	preExisting string
	// issueUUID pins the fixture issue so markers can be pre-computed.
	issueUUID string
}

func (f commentFlow) run(t *testing.T) (ClosureReport, error, []string, string) {
	t.Helper()
	revision := time.Date(2026, 11, 18, 1, 55, 0, 0, time.UTC)
	_ = revision
	var order []string
	var postedBody string
	base := newClosureCallerFor(t, f.issueUUID, f.team, f.owner, "started", "In Review", nil)
	saved := false
	wrapped := toolCall(func(ctx context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		switch p.Name {
		case "save_comment":
			order = append(order, "save_comment")
			if f.saveCommentErr != nil {
				return &mcp.CallToolResult{IsError: true,
					Content: []mcp.Content{&mcp.TextContent{Text: f.saveCommentErr.Error()}}}, nil
			}
			args := p.Arguments.(map[string]any)
			body := fmt.Sprint(args["body"])
			if !f.dropAfterWrite {
				postedBody = body
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"ok":true}`}}}, nil
		case "list_comments":
			order = append(order, "list_comments")
			items := []map[string]any{}
			if f.preExisting != "" {
				items = append(items, map[string]any{"id": "c0", "body": f.preExisting})
			}
			if postedBody != "" {
				items = append(items, map[string]any{"id": "c1", "body": postedBody})
			}
			raw, _ := json.Marshal(map[string]any{"comments": items})
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil
		case "save_issue":
			order = append(order, "save_issue")
			arg, ok := p.Arguments.(map[string]any)
			if !ok || arg["state"] != "done-id" {
				t.Fatalf("expected save_issue state=done-id, got %+v", p.Arguments)
			}
			saved = true
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"ok":true}`}}}, nil
		}
		res, err := base.CallTool(ctx, p)
		if err != nil {
			return res, err
		}
		// After the Done write, verification reads must see completed.
		if saved && p.Name == "get_issue" && len(res.Content) == 1 {
			text := res.Content[0].(*mcp.TextContent).Text
			text = strings.ReplaceAll(text, `"statusType":"started"`, `"statusType":"completed"`)
			text = strings.ReplaceAll(text, `"status":"In Review"`, `"status":"Done"`)
			res = &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
		}
		return res, err
	})
	ledger, err := OpenLedger(context.Background(), filepath.Join(t.TempDir(), "closure.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	baseOpts := ClosureOptions{Issue: testdataBundleIssue, Team: f.team, Owner: f.owner,
		Repo: "demo/api", BundlePath: filepath.Join("testdata", "acceptance.json")}
	preview, err := closeWithEvidence(context.Background(), nil, base, baseOpts, closureFixtureClock())
	if err != nil || preview.ExpectedUpdatedAt.IsZero() {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	opts := baseOpts
	opts.Apply = true
	opts.ExpectedUpdatedAt = preview.ExpectedUpdatedAt
	report, err := closeWithEvidence(context.Background(), ledger, wrapped, opts, closureFixtureClock())
	return report, err, order, postedBody
}

// TestClosePostsCommentBeforeDone asserts ordering: the verified evidence
// comment is written and read back BEFORE save_issue flips the issue to
// Done — never after.
func TestClosePostsCommentBeforeDone(t *testing.T) {
	team, owner := uuid.NewString(), uuid.NewString()
	f := commentFlow{team: team, owner: owner, issueUUID: uuid.NewString()}
	report, err, order, body := f.run(t)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if report.State != "closed" || !report.CommentPosted {
		t.Fatalf("expected closed + comment_posted, got %+v", report)
	}
	// Marker: comment binds issue UUID + expected revision.
	marker := evidenceCommentMarker(f.issueUUID, time.Date(2026, 11, 18, 1, 55, 0, 0, time.UTC))
	if !strings.Contains(body, marker) {
		t.Fatalf("comment must carry the idempotency marker %q, got: %s", marker, body)
	}
	if !strings.Contains(body, "Acceptance evidence verified") {
		t.Fatalf("comment must summarize the evidence, got: %s", body)
	}
	// Order: save_comment strictly before save_issue.
	ci, si := -1, -1
	for i, name := range order {
		if name == "save_comment" && ci < 0 {
			ci = i
		}
		if name == "save_issue" && si < 0 {
			si = i
		}
	}
	if ci < 0 || si < 0 || ci > si {
		t.Fatalf("save_comment must precede save_issue, order=%v", order)
	}
	// And the read-back verification happened between them.
	verified := false
	for i := range order {
		if i > ci && i < si && order[i] == "list_comments" {
			verified = true
		}
	}
	if !verified {
		t.Fatalf("list_comments verification must run between post and Done, order=%v", order)
	}
}

// TestCloseCommentWriteFailureBlocksDone: if the comment cannot be written,
// the issue must NOT transition — the record requirement is a gate.
func TestCloseCommentWriteFailureBlocksDone(t *testing.T) {
	team, owner := uuid.NewString(), uuid.NewString()
	f := commentFlow{team: team, owner: owner, issueUUID: uuid.NewString(),
		saveCommentErr: fmt.Errorf("slack-style 500")}
	report, err, order, _ := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "evidence comment not posted and verified") {
		t.Fatalf("expected comment-gate error, got %v", err)
	}
	if report.State == "closed" {
		t.Fatalf("issue must not close on comment failure: %+v", report)
	}
	for _, name := range order {
		if name == "save_issue" {
			t.Fatalf("save_issue must never run when the comment fails, order=%v", order)
		}
	}
}

// TestCloseCommentDroppedBlocksDone: write acked but read-back never sees
// it (dropped/delayed) — same gate, no Done.
func TestCloseCommentDroppedBlocksDone(t *testing.T) {
	team, owner := uuid.NewString(), uuid.NewString()
	f := commentFlow{team: team, owner: owner, issueUUID: uuid.NewString(),
		dropAfterWrite: true}
	report, err, order, _ := f.run(t)
	if err == nil || !strings.Contains(err.Error(), "not readable back") {
		t.Fatalf("expected dropped-comment error, got %v", err)
	}
	if report.State == "closed" {
		t.Fatalf("issue must not close on dropped comment: %+v", report)
	}
	for _, name := range order {
		if name == "save_issue" {
			t.Fatalf("save_issue must never run when the comment is unreadable, order=%v", order)
		}
	}
}

// TestCloseCommentIdempotentRetry: a marker already on the issue (prior
// partial attempt) short-circuits — no duplicate comment, close proceeds.
func TestCloseCommentIdempotentRetry(t *testing.T) {
	team, owner := uuid.NewString(), uuid.NewString()
	issueUUID := uuid.NewString()
	marker := evidenceCommentMarker(issueUUID, time.Date(2026, 11, 18, 1, 55, 0, 0, time.UTC))
	f := commentFlow{team: team, owner: owner, issueUUID: issueUUID,
		// Any actual save attempt would error — proves it is never called.
		saveCommentErr: fmt.Errorf("must not be called"),
		preExisting:    "prior record: " + marker}
	report, err, order, _ := f.run(t)
	if err != nil {
		t.Fatalf("idempotent retry must succeed, got %v", err)
	}
	if report.State != "closed" {
		t.Fatalf("expected closed, got %+v", report)
	}
	for _, name := range order {
		if name == "save_comment" {
			t.Fatalf("existing marker must skip save_comment, order=%v", order)
		}
	}
}
