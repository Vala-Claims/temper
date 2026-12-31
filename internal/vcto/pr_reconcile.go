package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxReconcileEvidence = 8

// prMergeEvidence is a bounded, read-only merge summary for Linear acceptance.
type prMergeEvidence struct {
	Number         int      `json:"number"`
	Head           string   `json:"head"`
	BaseRef        string   `json:"base_ref,omitempty"`
	HeadRef        string   `json:"head_ref,omitempty"`
	Merged         bool     `json:"merged"`
	MergeSHA       string   `json:"merge_sha,omitempty"`
	MergedBy       string   `json:"merged_by,omitempty"`
	MergedAt       string   `json:"merged_at,omitempty"`
	ReviewDecision string   `json:"review_decision,omitempty"`
	Checks         []string `json:"checks,omitempty"`
	Missing        []string `json:"missing,omitempty"`
	Notes          []string `json:"notes,omitempty"`
	unsafeChecks   bool
}

var mergeBranchIssuePattern = regexp.MustCompile(`(?i)(?:^|[/_-])(VAL-[0-9]+)(?:$|[/_-])`)

// branchRefIDs collects the issue references a branch name carries. A
// unique team-key pattern match (VAL-<n>, delimiter-bounded) wins over the
// generic ref shape: branches like "val-5787-signed-nov-2026" also match
// the generic pattern at "NOV-2026", which must not read as ambiguity.
func branchRefIDs(branch string) map[string]string {
	upper := strings.ToUpper(branch)
	ids := map[string]string{}
	for _, loc := range issueRef.FindAllStringIndex(upper, -1) {
		id := upper[loc[0]:loc[1]]
		if !strings.HasPrefix(id, "VAL-") {
			continue
		}
		beforeOK := loc[0] == 0 || upper[loc[0]-1] == '/' || upper[loc[0]-1] == '_' || upper[loc[0]-1] == '-'
		afterOK := loc[1] == len(upper) || upper[loc[1]] == '/' || upper[loc[1]] == '_' || upper[loc[1]] == '-'
		if beforeOK && afterOK {
			ids[id] = id
		}
	}
	if len(ids) > 0 {
		return ids
	}
	for _, id := range issueRef.FindAllString(upper, -1) {
		ids[id] = id
	}
	return ids
}

func mergeBranchIssue(branch string) string {
	ids := branchRefIDs(branch)
	if len(ids) != 1 {
		return ""
	}
	for id := range ids {
		if mergeBranchIssuePattern.MatchString(branch) {
			return id
		}
	}
	return branchIssue(branch, ids)
}

func fetchMergeEvidence(ctx context.Context, repo string, number int, head string) (prMergeEvidence, error) {
	ev := prMergeEvidence{Number: number, Head: head, Missing: []string{}}
	out, _, err := runBoundedGh(ctx, 64*1024, "pr", "view", fmt.Sprintf("%d", number), "-R", repo, "--json", "number,state,headRefOid,headRefName,baseRefName,mergedAt,mergeCommit,mergedBy,reviewDecision,statusCheckRollup")
	if err != nil {
		ev.Missing = append(ev.Missing, "github merge evidence query failed")
		return ev, nil
	}
	var payload struct {
		Number      int    `json:"number"`
		State       string `json:"state"`
		HeadRefOID  string `json:"headRefOid"`
		HeadRefName string `json:"headRefName"`
		BaseRefName string `json:"baseRefName"`
		MergedAt    string `json:"mergedAt"`
		MergedBy    *struct {
			Login string `json:"login"`
		} `json:"mergedBy"`
		ReviewDecision string `json:"reviewDecision"`
		MergeCommit    *struct {
			OID string `json:"oid"`
		} `json:"mergeCommit"`
		StatusCheckRollup []struct {
			Typename   string `json:"__typename"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
			Context    string `json:"context"`
		} `json:"statusCheckRollup"`
	}
	if json.Unmarshal([]byte(out), &payload) != nil {
		ev.Missing = append(ev.Missing, "github merge evidence malformed")
		return ev, nil
	}
	if payload.Number != number || !strings.EqualFold(payload.State, "MERGED") {
		ev.Missing = append(ev.Missing, "merged PR state could not be confirmed")
		return ev, nil
	}
	if head != "" && payload.HeadRefOID != "" && payload.HeadRefOID != head {
		ev.Missing = append(ev.Missing, "merge evidence head differs from job head")
	}
	ev.Merged = true
	ev.HeadRef, ev.BaseRef, ev.MergedAt, ev.ReviewDecision = payload.HeadRefName, payload.BaseRefName, payload.MergedAt, payload.ReviewDecision
	if payload.MergedBy != nil {
		ev.MergedBy = payload.MergedBy.Login
	}
	if payload.MergeCommit != nil && mergeCommitPattern.MatchString(payload.MergeCommit.OID) {
		ev.MergeSHA = payload.MergeCommit.OID
	} else {
		ev.Missing = append(ev.Missing, "merge commit not reported")
	}
	if payload.HeadRefOID != "" {
		ev.Head = payload.HeadRefOID
	}
	for _, c := range payload.StatusCheckRollup {
		name := c.Name
		if name == "" {
			name = c.Context
		}
		result := c.Conclusion
		if result == "" {
			result = c.State
		}
		if result == "" {
			result = c.Status
		}
		// Bound the summary, not the checks considered for a write.
		if strings.TrimSpace(name) == "" || result != "SUCCESS" || (c.Status != "" && c.Status != "COMPLETED") {
			ev.unsafeChecks = true
		}
		if len(ev.Checks) < maxReconcileEvidence {
			ev.Checks = append(ev.Checks, strings.TrimSpace(name+": "+result))
		}
	}
	if len(ev.Checks) == 0 {
		ev.Missing = append(ev.Missing, "no check rollup evidence")
	}
	if payload.ReviewDecision != "APPROVED" {
		ev.Missing = append(ev.Missing, "PR has no approved review decision")
	}
	return ev, nil
}

var mergeCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func reconcileMergeEvidence(ctx context.Context, profile, id string, ev prMergeEvidence, issueRefs map[string]string) (string, string, error) {
	if id == "" {
		return "no_unique_branch_issue", "branch has no unambiguous issue reference", nil
	}
	if profile == "" {
		return "linear_profile_required", "Linear profile required for read-only reconciliation", nil
	}
	transport, err := linearMCPTransport(ctx, profile, io.Discard)
	if err != nil {
		return "", "", err
	}
	session, err := openLinearMCPSession(ctx, transport)
	if err != nil {
		return "", "", err
	}
	defer session.Close()
	status, err := mergeStatusDetailed(ctx, session, id)
	if err != nil {
		if errors.Is(err, errLinearIssueNotFound) {
			return "no_unique_branch_issue", "branch issue not found in Linear workspace", nil
		}
		return "", "", err
	}
	reason := fmt.Sprintf("merge evidence: head=%s merge=%s mergedAt=%s review=%s checks=%d", ev.Head, ev.MergeSHA, ev.MergedAt, ev.ReviewDecision, len(ev.Checks))
	if status == "needs_acceptance" && len(ev.Missing) != 0 {
		return "needs_acceptance", reason + "; missing: " + strings.Join(ev.Missing, ", "), nil
	}
	return status, reason, nil
}

// dispatchHandoff is the dispatch consumer's handoff seam (a var so dispatch
// tests can stub the Linear write).
var dispatchHandoff = handoffWithOptionalOwner

// autoCloseMergedIssue is the post-merge acceptance consumer: with complete
// merge evidence (caller guarantees no missing evidence and safe checks) it
// closes the linked issue only through the same verified sequence as the
// manual closure command — ledger claim receipt, evidence comment posted
// and read back, revision re-check, Done transition, read-back verify,
// journal finish. The issue must already be In Review (the pre-merge
// handoff); anything else is reported needs_acceptance without writing.
func autoCloseMergedIssue(ctx context.Context, o PRDispatchOptions, ledger *Ledger, ev prMergeEvidence, issue string) (string, string, error) {
	transport, err := linearMCPTransport(ctx, o.Profile, io.Discard)
	if err != nil {
		return "close_unverified", "", err
	}
	session, err := openLinearMCPSession(ctx, transport)
	if err != nil {
		return "close_unverified", "", err
	}
	defer session.Close()
	return closeMergedIssue(ctx, session, ledger, o.Repo, ev, issue)
}

func closeMergedIssue(ctx context.Context, caller linearToolCaller, ledger *Ledger, repo string, ev prMergeEvidence, issue string) (string, string, error) {
	row, err := readClosureIssue(ctx, caller, issue)
	if err != nil {
		if errors.Is(err, errLinearIssueNotFound) {
			return "no_unique_branch_issue", "branch issue not found in Linear workspace", nil
		}
		return "close_unverified", "", err
	}
	if row.ID != issue {
		return "close_unverified", "", fmt.Errorf("unverified linked Linear issue")
	}
	if row.StatusType == "completed" {
		return "already_completed", "issue already completed", nil
	}
	if row.StatusType != "started" || !strings.EqualFold(row.Status, "In Review") || !row.ArchivedAt.IsZero() {
		return "needs_acceptance", "issue is not In Review; auto-close requires the pre-merge handoff first", nil
	}
	if uid, perr := uuid.Parse(row.UUID); perr != nil || uid.String() != row.UUID {
		return "close_unverified", "", fmt.Errorf("Linear did not return a stable issue UUID")
	}
	done, err := findUniqueDoneStatus(ctx, caller, row.TeamID)
	if err != nil {
		return "close_unverified", "", err
	}
	if done == "" {
		return "needs_acceptance", "no unique Done status for the issue team", nil
	}
	scope, err := Enroll([]string{repo}, []string{row.TeamID})
	if err != nil {
		return "close_unverified", "", err
	}
	if ledger == nil {
		return "close_unverified", "", fmt.Errorf("a shared ledger is required for auto-close")
	}
	key := "closure:" + row.UUID + ":" + row.UpdatedAt.UTC().Format(time.RFC3339Nano)
	claimed, err := ledger.ClaimAction(ctx, scope, key, "linear", time.Now().Add(time.Minute))
	if err != nil {
		return "close_unverified", "", err
	}
	if !claimed {
		return "needs_acceptance", "closure already attempted for this issue revision; inspect Linear and the ledger", nil
	}
	marker := evidenceCommentMarker(row.UUID, row.UpdatedAt) + fmt.Sprintf(":%s#%d:%s", repo, ev.Number, ev.MergeSHA)
	body := fmt.Sprintf("**Temper VCTO closed this issue after merge verification**\n\nPR: https://github.com/%s/pull/%d\nMerge commit: %s\nMerged at: %s by %s\nReview decision: %s\nChecks: %s\n\nClosure record: %s\n",
		repo, ev.Number, ev.MergeSHA, ev.MergedAt, ev.MergedBy, ev.ReviewDecision, strings.Join(ev.Checks, ", "), marker)
	if err := postEvidenceComment(ctx, caller, row.UUID, marker, body); err != nil {
		return "close_unverified", "evidence comment not posted and verified; issue left In Review, journal claim retained", err
	}
	current, err := readClosureIssue(ctx, caller, row.UUID)
	if err != nil || !current.sameRevision(row) || !current.sameTarget(row) {
		return "close_unverified", "issue revision changed during auto-close; Done not submitted, journal claim retained", fmt.Errorf("issue revision could not be confirmed")
	}
	_, _ = caller.CallTool(ctx, &mcp.CallToolParams{Name: "save_issue", Arguments: map[string]any{"id": row.UUID, "state": done}})
	got, err := readClosureIssue(ctx, caller, row.UUID)
	if err != nil || got.UUID != row.UUID || got.StatusType != "completed" || !got.sameTarget(row) || !strings.EqualFold(got.Status, "Done") {
		return "close_unverified", "Linear closure could not be verified; journal claim retained", fmt.Errorf("Linear closure could not be verified")
	}
	ok, err := ledger.FinishAction(ctx, scope, key, "linear", "closed:"+got.Status)
	if err != nil || !ok {
		return "close_unverified", "Linear closure verified but the journal could not record verification; inspect before retrying", fmt.Errorf("could not record closure verification")
	}
	return "closed", fmt.Sprintf("closed after verified merge %s#%d (%s)", repo, ev.Number, ev.MergeSHA), nil
}

func mergeStatusDetailed(ctx context.Context, caller linearToolCaller, id string) (string, error) {
	var row struct {
		ID, StatusType, UpdatedAt string
	}
	if err := readTriageTool(ctx, caller, "get_issue", map[string]any{"id": id, "fields": []string{"id", "statusType", "updatedAt"}}, &row); err != nil {
		return "", err
	}
	if row.ID != id || row.StatusType == "" {
		return "", fmt.Errorf("unverified linked Linear issue")
	}
	switch row.StatusType {
	case "completed":
		return "already_completed", nil
	case "canceled":
		return "canceled_review_required", nil
	case "triage", "backlog", "unstarted", "started":
		return "needs_acceptance", nil
	default:
		return "unknown_workflow_state", nil
	}
}
