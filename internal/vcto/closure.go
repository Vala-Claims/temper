package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ClosureReport is the preview or applied outcome of closing a Linear issue
// against a verified acceptance bundle. The state field reports what happened:
//
//	"preview"           — read-only verification; no Linear write attempted
//	"not_ready"         — bundle or issue blocked the close (see Blockers)
//	"already_closed"    — issue was already in a completed status; no-op
//	"closed"            — Linear confirmed the state transition to Done
//	"uncertain"         — merged closure write not verified; claim retained
type ClosureReport struct {
	Issue             string                  `json:"issue"`
	IssueUUID         string                  `json:"issue_uuid,omitempty"`
	Team              string                  `json:"team"`
	Repository        string                  `json:"repository"`
	Owner             string                  `json:"owner"`
	DoneState         string                  `json:"done_state,omitempty"`
	FromState         string                  `json:"from_state,omitempty"`
	MergedPR          int                     `json:"merged_pr,omitempty"`
	MergeSHA          string                  `json:"merge_sha,omitempty"`
	Deployments       []DeploymentObservation `json:"deployments,omitempty"`
	EvidenceSummary   string                  `json:"evidence_summary"`
	ExpectedUpdatedAt time.Time               `json:"expected_updated_at,omitempty"`
	Blockers          []string                `json:"blockers"`
	State             string                  `json:"state"`
	// CommentPosted reports the evidence comment was posted AND verified on
	// the issue before any state transition (plan: "post and verify an
	// idempotent Linear comment before Done").
	CommentPosted bool `json:"comment_posted,omitempty"`
}

// ClosureOptions bounds a close call.
type ClosureOptions struct {
	Profile              string
	Issue                string
	Team                 string
	Repo                 string
	Owner                string
	BundlePath           string
	LedgerPath           string
	Apply                bool
	ExpectedUpdatedAt    time.Time
	MergedPR             int
	MergeSHA             string
	AuthorizeMergedClose bool
	Observe              func(context.Context, string) (DeploymentObservation, error)
}

// CloseWithEvidence previews or applies the Linear closure for one triaged
// issue whose verified acceptance evidence has already been produced
// upstream. Preview mode runs the full validation chain without writes;
// apply mode requires an explicit --expected-updated-at from the preview
// and verifies the transition via a read-back.
func CloseWithEvidence(ctx context.Context, opts ClosureOptions, stderr io.Writer) (ClosureReport, error) {
	if err := opts.validateMerge(); err != nil {
		return ClosureReport{}, err
	}
	s, err := openTriageSession(ctx, opts.Profile, opts.Issue, opts.Team, opts.Repo, opts.Owner, stderr)
	if err != nil {
		return ClosureReport{}, err
	}
	defer s.Close()
	if opts.Apply {
		ledger, err := OpenLedger(ctx, opts.LedgerPath)
		if err != nil {
			return ClosureReport{}, err
		}
		defer ledger.Close()
		return closeWithEvidence(ctx, ledger, s, opts, time.Now)
	}
	return closeWithEvidence(ctx, nil, s, opts, time.Now)
}

type closureIssue struct {
	ID, UUID, TeamID, Status, StatusType, AssigneeID string
	UpdatedAt, ArchivedAt                            time.Time
}

func closeWithEvidence(ctx context.Context, ledger *Ledger, caller linearToolCaller, opts ClosureOptions, clock func() time.Time) (ClosureReport, error) {
	out := ClosureReport{Issue: opts.Issue, Team: opts.Team, Repository: opts.Repo, Owner: opts.Owner, Blockers: []string{}, State: "preview"}
	if opts.BundlePath == "" {
		return out, fmt.Errorf("--bundle is required")
	}
	f, err := os.Open(opts.BundlePath)
	if err != nil {
		return out, fmt.Errorf("open acceptance bundle: %w", err)
	}
	var bundle acceptanceBundle
	report, err := readAcceptancePreview(f, clock(), &bundle)
	_ = f.Close()
	if err != nil {
		return out, fmt.Errorf("verify acceptance bundle: %w", err)
	}
	if report.Issue != opts.Issue {
		return out, fmt.Errorf("acceptance bundle is for issue %q, not %q", report.Issue, opts.Issue)
	}
	for _, b := range report.Blockers {
		out.Blockers = append(out.Blockers, "bundle: "+b)
	}
	out.EvidenceSummary = summarizeEvidence(report)
	if err := opts.validateMerge(); err != nil {
		return out, err
	}
	out.MergedPR, out.MergeSHA = opts.MergedPR, opts.MergeSHA
	row, err := readClosureIssue(ctx, caller, opts.Issue)
	if err != nil {
		return out, err
	}
	if row.ID != opts.Issue || row.TeamID != opts.Team || row.AssigneeID != opts.Owner {
		return out, fmt.Errorf("Linear issue does not match the requested team and owner")
	}
	if !row.ArchivedAt.IsZero() {
		out.Blockers = append(out.Blockers, "issue is archived")
	}
	out.IssueUUID = row.UUID
	out.ExpectedUpdatedAt = row.UpdatedAt
	if opts.MergedPR != 0 {
		out.FromState = row.Status
	}
	if row.StatusType == "completed" {
		out.State = "already_closed"
		return out, nil
	}
	if !strings.EqualFold(row.Status, "In Review") || row.StatusType != "started" {
		out.Blockers = append(out.Blockers, "issue must be In Review before closing")
	}
	done, err := findUniqueDoneStatus(ctx, caller, opts.Team)
	if err != nil {
		return out, err
	}
	if done == "" {
		out.Blockers = append(out.Blockers, "no unique Done status for this team")
	}
	out.DoneState = done
	if opts.MergedPR != 0 && len(out.Blockers) == 0 {
		if row.UpdatedAt.IsZero() || row.UpdatedAt.After(clock()) {
			out.Blockers = append(out.Blockers, "missing or future Linear revision")
		} else if err := out.verifyMergedPR(ctx, opts, bundle, clock); err != nil {
			out.Blockers = append(out.Blockers, err.Error())
		}
	}
	if len(out.Blockers) > 0 {
		out.State = "not_ready"
		return out, nil
	}
	if !opts.Apply {
		return out, nil
	}
	if opts.ExpectedUpdatedAt.IsZero() || !row.UpdatedAt.Equal(opts.ExpectedUpdatedAt) {
		return out, fmt.Errorf("issue revision differs from the preview; rerun without --apply")
	}
	uid, err := uuid.Parse(row.UUID)
	if err != nil || uid.String() != row.UUID {
		return out, fmt.Errorf("Linear did not return a stable issue UUID")
	}
	scope, err := Enroll([]string{opts.Repo}, []string{opts.Team})
	if err != nil {
		return out, err
	}
	if ledger == nil {
		return out, fmt.Errorf("a shared ledger is required when --apply is set")
	}
	key := "closure:" + row.UUID + ":" + opts.ExpectedUpdatedAt.UTC().Format(time.RFC3339Nano)
	claimed, err := ledger.ClaimAction(ctx, scope, key, "linear", clock().Add(time.Minute))
	if err != nil {
		return out, err
	}
	if !claimed {
		return out, fmt.Errorf("closure already attempted for this issue revision; inspect Linear before retrying")
	}
	// Preflight: re-read to make sure nothing changed between preview and write.
	latest, err := readClosureIssue(ctx, caller, row.UUID)
	if err != nil {
		return out, fmt.Errorf("preflight could not verify issue; no update submitted: %w", err)
	}
	if !latest.sameRevision(row) || (opts.MergedPR != 0 && !latest.sameTarget(row)) {
		return out, fmt.Errorf("issue changed before updating; no update submitted")
	}
	// Post the evidence comment BEFORE the Done transition and verify it
	// landed. A dropped or unverifiable comment leaves the issue In Review
	// with the journal claim retained — the record must exist on the issue
	// before the issue says Done.
	title := "Temper VCTO closed this issue"
	marker := evidenceCommentMarker(row.UUID, opts.ExpectedUpdatedAt)
	if opts.MergedPR != 0 {
		title = fmt.Sprintf("%s#%d verified before requesting Done", opts.Repo, opts.MergedPR)
		marker += fmt.Sprintf(":%s#%d:%s", opts.Repo, opts.MergedPR, opts.MergeSHA)
	}
	body := buildEvidenceComment(report, clock(), marker, title)
	if err := postEvidenceComment(ctx, caller, row.UUID, marker, body); err != nil {
		if opts.MergedPR != 0 {
			out.State = "uncertain"
		}
		return out, fmt.Errorf("evidence comment not posted and verified; issue left In Review, journal claim retained: %w", err)
	}
	out.CommentPosted = true
	if opts.MergedPR != 0 {
		// Comment verification takes extra round trips. Do not overwrite a
		// concurrent edit or state change during that interval.
		current, err := readClosureIssue(ctx, caller, row.UUID)
		if err != nil || !current.sameRevision(row) || !current.sameTarget(row) {
			out.State = "uncertain"
			return out, fmt.Errorf("issue revision could not be confirmed after evidence comment; Done not submitted, journal claim retained")
		}
	}
	_, _ = caller.CallTool(ctx, &mcp.CallToolParams{Name: "save_issue", Arguments: map[string]any{"id": row.UUID, "state": done}})
	got, err := readClosureIssue(ctx, caller, row.UUID)
	if err != nil || got.UUID != row.UUID || got.StatusType != "completed" ||
		(opts.MergedPR != 0 && (!got.sameTarget(row) || !strings.EqualFold(got.Status, "Done"))) {
		if opts.MergedPR != 0 {
			out.State = "uncertain"
		}
		return out, fmt.Errorf("Linear closure could not be verified; journal claim retained")
	}
	ok, err := ledger.FinishAction(ctx, scope, key, "linear", "closed:"+got.Status)
	if err != nil || !ok {
		return out, fmt.Errorf("Linear closure verified but the journal could not record verification; inspect before retrying")
	}
	out.State = "closed"
	return out, nil
}

// errLinearIssueNotFound marks a Linear read for an issue that does not
// exist in the active workspace (e.g. a branch naming another team's
// issue). Callers that poll on branches treat it as terminal, not as a
// retryable error, so one foreign-branch job cannot fail every pass.
var errLinearIssueNotFound = errors.New("linear issue not found")

// isLinearNotFound reports whether an MCP error result carries Linear's
// not-found rejection ("Could not find referenced Issue.").
func isLinearNotFound(r *mcp.CallToolResult) bool {
	if r == nil {
		return false
	}
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok && strings.Contains(tc.Text, "Could not find referenced Issue") {
			return true
		}
	}
	return false
}

func readClosureIssue(ctx context.Context, caller linearToolCaller, id string) (closureIssue, error) {
	var row closureIssue
	raw, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: "get_issue", Arguments: map[string]any{"id": id, "fields": []string{"id", "uuid", "teamId", "status", "statusType", "assigneeId", "updatedAt", "archivedAt"}}})
	if err != nil {
		return row, fmt.Errorf("Linear MCP get_issue: %w", err)
	}
	if raw == nil || raw.IsError {
		if isLinearNotFound(raw) {
			return row, fmt.Errorf("Linear MCP get_issue: %w", errLinearIssueNotFound)
		}
		return row, fmt.Errorf("Linear MCP get_issue rejected the request")
	}
	if err := decodeMCPResult(raw, &row); err != nil {
		return row, err
	}
	return row, nil
}

func findUniqueDoneStatus(ctx context.Context, caller linearToolCaller, team string) (string, error) {
	var statuses []struct{ ID, Type, Name string }
	raw, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: "list_issue_statuses", Arguments: map[string]any{"team": team}})
	if err != nil {
		return "", fmt.Errorf("Linear MCP list_issue_statuses: %w", err)
	}
	if raw == nil || raw.IsError {
		return "", fmt.Errorf("Linear MCP list_issue_statuses rejected the request")
	}
	if err := decodeMCPResult(raw, &statuses); err != nil {
		return "", err
	}
	id, count := "", 0
	for _, s := range statuses {
		if s.Type == "completed" && strings.EqualFold(s.Name, "Done") && s.ID != "" {
			id = s.ID
			count++
		}
	}
	if count != 1 {
		return "", nil
	}
	return id, nil
}

func decodeMCPResult(r *mcp.CallToolResult, dest any) error {
	var data []byte
	if r.StructuredContent != nil {
		raw, err := json.Marshal(r.StructuredContent)
		if err != nil {
			return err
		}
		data = raw
	} else if len(r.Content) == 1 {
		if text, ok := r.Content[0].(*mcp.TextContent); ok {
			data = []byte(text.Text)
		}
	}
	if len(data) == 0 || string(data) == "null" {
		return fmt.Errorf("empty Linear MCP result")
	}
	if err := json.Unmarshal(data, dest); err != nil {
		return fmt.Errorf("decode Linear MCP result: %w", err)
	}
	return nil
}

func summarizeEvidence(r AcceptanceReport) string {
	if r.EvidenceComplete {
		return fmt.Sprintf("verified acceptance evidence for %s", r.Issue)
	}
	return fmt.Sprintf("acceptance bundle for %s has %d blocker(s)", r.Issue, len(r.Blockers))
}

// evidenceCommentMarker is the idempotency key embedded in every closure
// comment. It binds the comment to one issue and one expected revision, so
// a retried closure recognizes its own comment instead of double-posting.
func evidenceCommentMarker(issueUUID string, expected time.Time) string {
	return "temper-closure:" + issueUUID + ":" + expected.UTC().Format(time.RFC3339Nano)
}

// buildEvidenceComment renders the operator-facing record posted to the
// Linear issue before it transitions to Done: what evidence was verified,
// when, and the marker that makes the write idempotent.
func buildEvidenceComment(report AcceptanceReport, verifiedAt time.Time, marker, title string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Acceptance evidence verified — %s**\n\n", title)
	fmt.Fprintf(&b, "%s\n\n", summarizeEvidence(report))
	b.WriteString("Verified gates:\n")
	b.WriteString("- acceptance bundle passed preview (no blockers)\n")
	b.WriteString("- deployed revision observed live before and after the acceptance run\n")
	b.WriteString("- issue was In Review with the configured owner at the expected revision\n\n")
	fmt.Fprintf(&b, "Verified at: %s (UTC)\n\n", verifiedAt.UTC().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "Closure record: %s\n", marker)
	return b.String()
}

// postEvidenceComment writes the closure comment and verifies it is readable
// back. Idempotent: if a comment carrying this marker already exists on the
// issue (a retry after a partial write), it is treated as posted. An
// unverifiable write is an error — the caller must not transition the issue.
func postEvidenceComment(ctx context.Context, caller linearToolCaller, issueID, marker, body string) error {
	found, err := commentWithMarkerExists(ctx, caller, issueID, marker)
	if err != nil {
		return fmt.Errorf("check existing closure comment: %w", err)
	}
	if found {
		return nil // idempotent retry: the record already exists
	}
	res, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: "save_comment", Arguments: map[string]any{
		"issueId": issueID,
		"body":    body,
	}})
	if err != nil {
		return fmt.Errorf("save_comment: %w", err)
	}
	if res == nil || res.IsError {
		return fmt.Errorf("Linear save_comment rejected the evidence comment")
	}
	// Verify: read the issue's comments back and require the marker.
	found, err = commentWithMarkerExists(ctx, caller, issueID, marker)
	if err != nil {
		return fmt.Errorf("verify closure comment: %w", err)
	}
	if !found {
		return fmt.Errorf("comment write not readable back; dropped or delayed")
	}
	return nil
}

// commentWithMarkerExists reads an issue's comments and looks for the
// closure marker in any body.
func commentWithMarkerExists(ctx context.Context, caller linearToolCaller, issueID, marker string) (bool, error) {
	res, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: "list_comments", Arguments: map[string]any{
		"issueId": issueID,
	}})
	if err != nil {
		return false, fmt.Errorf("list_comments: %w", err)
	}
	if res == nil || res.IsError {
		return false, fmt.Errorf("Linear list_comments rejected the request")
	}
	var data []byte
	if res.StructuredContent != nil {
		if data, err = json.Marshal(res.StructuredContent); err != nil {
			return false, err
		}
	} else if len(res.Content) == 1 {
		if text, ok := res.Content[0].(*mcp.TextContent); ok {
			data = []byte(text.Text)
		}
	}
	// Search raw JSON text for the marker: comment payloads vary by Linear
	// API version, and the marker is an exact opaque string.
	return bytes.Contains(data, []byte(marker)), nil
}
