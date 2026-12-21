package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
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

func mergeBranchIssue(branch string) string {
	matches := issueRef.FindAllString(strings.ToUpper(branch), -1)
	ids := map[string]string{}
	for _, id := range matches {
		ids[id] = id
	}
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
		return "", "", err
	}
	reason := fmt.Sprintf("merge evidence: head=%s merge=%s mergedAt=%s review=%s checks=%d", ev.Head, ev.MergeSHA, ev.MergedAt, ev.ReviewDecision, len(ev.Checks))
	if status == "needs_acceptance" && len(ev.Missing) != 0 {
		return "needs_acceptance", reason + "; missing: " + strings.Join(ev.Missing, ", "), nil
	}
	return status, reason, nil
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
