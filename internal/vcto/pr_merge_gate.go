package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// PRMergePolicy is the per-repository opt-in for automatic merges. Branches is
// an exact allowlist of eligible base branches; there is no override flag.
type PRMergePolicy struct {
	Repo                      string   `json:"repo"`
	Branches                  []string `json:"branches"`
	AllowMerge                bool     `json:"allow_merge"`
	AllowAdminOverride        bool     `json:"allow_admin_override,omitempty"`
	AllowStaleReviewDismissal bool     `json:"allow_stale_review_dismissal,omitempty"`
	// LinearHandoff makes the gate require (read-only) that the branch's
	// linked Linear issue is already handed off: In Review with this PR
	// attached. The handoff write itself happens in the dispatch consumer,
	// never under the merge lock. Pins are required when enabled.
	LinearHandoff bool   `json:"linear_handoff,omitempty"`
	LinearProfile string `json:"linear_profile,omitempty"`
	LinearTeam    string `json:"linear_team,omitempty"`
	LinearOwner   string `json:"linear_owner,omitempty"`
}

func (p *PRMergePolicy) UnmarshalJSON(data []byte) error {
	bad := fmt.Errorf("invalid PR merge policy")
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return bad
	}
	var next PRMergePolicy
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return bad
		}
		seen[key] = true
		switch key {
		case "repo":
			if dec.Decode(&next.Repo) != nil {
				return bad
			}
		case "branches":
			if dec.Decode(&next.Branches) != nil {
				return bad
			}
		case "allow_merge":
			if dec.Decode(&next.AllowMerge) != nil {
				return bad
			}
		case "allow_admin_override":
			if dec.Decode(&next.AllowAdminOverride) != nil {
				return bad
			}
		case "allow_stale_review_dismissal":
			if dec.Decode(&next.AllowStaleReviewDismissal) != nil {
				return bad
			}
		case "linear_handoff":
			if dec.Decode(&next.LinearHandoff) != nil {
				return bad
			}
		case "linear_profile":
			if dec.Decode(&next.LinearProfile) != nil {
				return bad
			}
		case "linear_team":
			if dec.Decode(&next.LinearTeam) != nil {
				return bad
			}
		case "linear_owner":
			if dec.Decode(&next.LinearOwner) != nil {
				return bad
			}
		default:
			return bad
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return bad
	}
	if dec.Decode(new(any)) != io.EOF {
		return bad
	}
	if !seen["repo"] || !seen["branches"] || !seen["allow_merge"] {
		return bad
	}
	*p = next
	return nil
}

// mainDeployBlockers prevents merging another PR while a main deployment
// workflow is still active. The deploy workflow serializes runs, and a new
// pending run can replace an older pending deploy; wait for completion first.
// maxActiveDeployAge bounds how long a queued or running deploy can hold a
// merge back. A workflow that never starts is abandoned, not in progress.
const maxActiveDeployAge = 2 * time.Hour

func mainDeployBlockers(ctx context.Context, repo string, run ghRunner) []string {
	return deployRunBlockers(ctx, repo, run, "")
}

// Completed runs can push a pending deploy out of the recent page. Before
// writing, check each active status directly, then refresh the recent page
// for runs created or transitioning during those reads.
func finalDeployBlockers(ctx context.Context, repo string, run ghRunner) []string {
	for _, status := range []string{"requested", "waiting", "pending", "queued", "in_progress"} {
		if blockers := deployRunBlockers(ctx, repo, run, status); len(blockers) > 0 {
			return blockers
		}
	}
	return mainDeployBlockers(ctx, repo, run)
}

func deployRunBlockers(ctx context.Context, repo string, run ghRunner, status string) []string {
	args := []string{"run", "list", "-R", "github.com/" + repo, "--branch", "main", "--limit", "100", "--json", "databaseId,workflowName,status,createdAt"}
	if status != "" {
		args = append(args, "--status", status)
	}
	raw, err := run(ctx, args...)
	if err != nil {
		return []string{"main deployment status unavailable"}
	}
	var runs []struct {
		DatabaseID   int64  `json:"databaseId"`
		WorkflowName string `json:"workflowName"`
		Status       string `json:"status"`
		CreatedAt    string `json:"createdAt"`
	}
	if json.Unmarshal(raw, &runs) != nil || runs == nil {
		return []string{"invalid main deployment status"}
	}
	var out []string
	for _, r := range runs {
		if strings.EqualFold(r.Status, "completed") {
			continue
		}
		if strings.TrimSpace(r.WorkflowName) == "" || r.Status == "" {
			return []string{"invalid main deployment status"}
		}
		if !strings.Contains(strings.ToLower(r.WorkflowName), "deploy") {
			continue
		}
		// A run that has been queued for weeks is abandoned, not in
		// progress. It must never block a merge forever.
		if stale, known := deployRunStale(r.CreatedAt); known && stale {
			continue
		}
		out = append(out, fmt.Sprintf("main deployment in progress: %s run %d", r.WorkflowName, r.DatabaseID))
	}
	if status != "" && len(runs) >= 100 && len(out) == 0 {
		return []string{"incomplete main deployment status: too many " + status + " runs"}
	}
	return out
}

// deployRunStale reports whether a run has been waiting far longer than any
// real deployment. An unknown creation time is never treated as stale.
func deployRunStale(createdAt string) (bool, bool) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(createdAt))
	if err != nil {
		return false, false
	}
	return time.Since(t) > maxActiveDeployAge, true
}

// PRMergeOptions selects one PR at one exact head behind the opt-in policy.
type PRMergeOptions struct {
	Repo, DB, Head string
	PR             int
	Policy         PRMergePolicy
	Bots           []string
	Apply          bool
	requeueReview  bool
}

// PRMergeReport is the composed gate: GitHub readiness, policy, pause and
// independent-review evidence. It is a readiness report, never itself
// permission to merge.
type PRMergeReport struct {
	Repo                  string   `json:"repo"`
	PR                    int      `json:"pr"`
	Head                  string   `json:"head"`
	Base                  string   `json:"base"`
	Ready                 bool     `json:"ready"`
	NeedsReview           bool     `json:"needs_review"`
	Approvals             []string `json:"current_head_approvals"`
	Blockers              []string `json:"blockers"`
	IndependentReview     string   `json:"independent_review"`
	ReviewRecovery        string   `json:"review_recovery,omitempty"`
	Reviewer              string   `json:"reviewer,omitempty"`
	Paused                string   `json:"paused,omitempty"`
	AdminOverride         bool     `json:"admin_override,omitempty"`
	StaleChangesRequested []string `json:"stale_changes_requested,omitempty"`
	StaleReviewsDismissed []string `json:"stale_reviews_dismissed,omitempty"`
	LinearHandoff         string   `json:"linear_handoff,omitempty"`
	State                 string   `json:"state"`
	MergeCommit           string   `json:"merge_commit,omitempty"`
	Error                 string   `json:"error,omitempty"`
}

// mergeEvidence classifies the controller-admitted review evidence for the
// exact merge head. Anything less than a clean admitted run at this head —
// from an independent reviewer — fails closed; only infrastructure failures
// (unreadable or tampered admissions) are errors, absent evidence is a state.
func mergeEvidence(ctx context.Context, l *Ledger, repo string, pr int, head string) (string, string, error) {
	a, report, found, err := l.latestReviewAdmission(ctx, repo, pr)
	if err != nil {
		var unavailable *admittedReviewReportError
		if errors.As(err, &unavailable) {
			a = unavailable.admission
			if a.Head != head {
				return "stale", a.Reviewer, nil
			}
			return "unavailable", a.Reviewer, err
		}
		return "missing", "", err
	}
	if !found || strings.TrimSpace(a.Reviewer) == "" {
		return "missing", "", nil
	}
	if a.Head != head {
		return "stale", a.Reviewer, nil
	}
	if len(report.Findings) > 0 {
		return "findings", a.Reviewer, nil
	}
	return "clean", a.Reviewer, nil
}

func dismissStaleReviews(ctx context.Context, ids []string, message string, run func(context.Context, ...string) ([]byte, error)) error {
	query := `mutation($id:ID!,$message:String!){dismissPullRequestReview(input:{pullRequestReviewId:$id,message:$message}){pullRequestReview{id state}}}`
	for _, id := range ids {
		if id == "" || !commentNodeIDPattern.MatchString(id) {
			return fmt.Errorf("invalid stale review node id")
		}
		out, err := run(ctx, "api", "graphql", "--hostname", "github.com", "-f", "query="+query, "-f", "id="+id, "-f", "message="+message)
		if err != nil {
			return fmt.Errorf("GitHub review dismissal failed")
		}
		var r struct {
			Errors []json.RawMessage
			Data   struct {
				DismissPullRequestReview struct {
					PullRequestReview struct {
						ID    string `json:"id"`
						State string `json:"state"`
					} `json:"pullRequestReview"`
				} `json:"dismissPullRequestReview"`
			} `json:"data"`
		}
		if json.Unmarshal(out, &r) != nil || len(r.Errors) != 0 ||
			r.Data.DismissPullRequestReview.PullRequestReview.ID != id ||
			r.Data.DismissPullRequestReview.PullRequestReview.State != "DISMISSED" {
			return fmt.Errorf("GitHub did not confirm review dismissal")
		}
	}
	return nil
}

// GateProtectedMerge previews or applies one policy-gated squash merge,
// composing the existing GitHub review gate with an opt-in repository policy,
// controller-admitted independent review evidence, an unpaused ledger and an
// exact head SHA. It never bypasses branch protection and offers no override.
// checkLinearHandoffLink is the merge gate's read-only handoff verification:
// the branch must uniquely link a Linear issue that is In Review, owned by
// the pinned assignee on the pinned team, with this PR attached. It performs
// no Linear writes — the dispatch consumer owns the handoff write — so a
// Linear outage fails closed here without any partial state. A var so gate
// tests can stub the Linear read.
var checkLinearHandoffLink = func(ctx context.Context, p PRMergePolicy, repo string, pr int, branch string) (string, bool, error) {
	issue := mergeBranchIssue(branch)
	if issue == "" {
		return "", false, nil
	}
	transport, err := linearMCPTransport(ctx, p.LinearProfile, io.Discard)
	if err != nil {
		return issue, false, err
	}
	session, err := openLinearMCPSession(ctx, transport)
	if err != nil {
		return issue, false, err
	}
	defer session.Close()
	var row handoffIssue
	if err := readTriageTool(ctx, session, "get_issue", map[string]any{"id": issue,
		"fields": []string{"id", "uuid", "teamId", "status", "statusType", "assigneeId", "updatedAt", "archivedAt", "attachments"}}, &row); err != nil {
		return issue, false, err
	}
	url := fmt.Sprintf("https://github.com/%s/pull/%d", repo, pr)
	linked := false
	for _, a := range row.Attachments {
		if strings.EqualFold(strings.TrimRight(a.URL, "/"), url) {
			linked = true
		}
	}
	ok := row.ID == issue && row.TeamID == p.LinearTeam && (p.LinearOwner == "" || row.AssigneeID == p.LinearOwner) &&
		row.ArchivedAt.IsZero() && row.StatusType == "started" &&
		strings.EqualFold(row.Status, "In Review") && linked
	return issue, ok, nil
}

func GateProtectedMerge(ctx context.Context, o PRMergeOptions) (PRMergeReport, error) {
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "gh", args...).Output()
	}
	return gateProtectedMerge(ctx, o, run)
}

func gateProtectedMerge(ctx context.Context, o PRMergeOptions, run ghRunner) (out PRMergeReport, err error) {
	if o.PR < 1 || !gitHubHead.MatchString(o.Head) {
		return out, fmt.Errorf("require a PR and exact head")
	}
	pass, err := beginMergePass(ctx, o.Repo, o.DB, o.Policy, o.Apply)
	if err != nil {
		return out, err
	}
	defer pass.close(&err)
	return pass.gate(ctx, o, run)
}

func (pass *mergePass) gate(ctx context.Context, o PRMergeOptions, run ghRunner) (PRMergeReport, error) {
	var out PRMergeReport
	p, l, scope := o.Policy, pass.ledger, pass.scope
	now := time.Now()
	pauses, err := l.readPauses(ctx, now)
	if err != nil {
		return out, err
	}
	pauseReason := ""
	if reason, blocked := pauseBlockReason(pauses, PauseScopeRepository, o.Repo, now); blocked {
		pauseReason = reason
	}
	gate, err := inspectReviewGate(ctx, o.Repo, o.PR, o.Bots, run)
	if err != nil {
		return out, err
	}
	if gate.Head != o.Head {
		return out, fmt.Errorf("current PR head differs from the expected head")
	}
	mergeKey := fmt.Sprintf("merge:%s#%d", strings.ToLower(o.Repo), o.PR)
	hasReceipt := false
	if _, found, err := noticeOutcome(ctx, l, scope, mergeKey); err != nil {
		return out, err
	} else if found {
		hasReceipt = true
	}
	staleChanges := slices.Clone(gate.StaleChangesRequested)
	staleDismissed := []string{}
	if o.Apply && !hasReceipt && p.AllowStaleReviewDismissal && len(gate.staleReviewIDs) > 0 &&
		!gate.CurrentChangesRequested && !gate.AgentCommit && gate.Mergeable && gate.ChecksGreen && len(gate.Approvals) > 0 {
		message := fmt.Sprintf("Superseded stale change request: current head %.12s has passing checks and a qualifying approval; requested fixes are in place.", o.Head)
		if err := dismissStaleReviews(ctx, gate.staleReviewIDs, message, run); err != nil {
			return out, fmt.Errorf("dismiss stale review: %w", err)
		}
		staleDismissed = append(staleDismissed, gate.StaleChangesRequested...)
		gate, err = inspectReviewGate(ctx, o.Repo, o.PR, o.Bots, run)
		if err != nil {
			return out, err
		}
		if gate.Head != o.Head {
			return out, fmt.Errorf("current PR head differs from expected after stale-review dismissal")
		}
	}
	evidence, reviewer, evidenceErr := mergeEvidence(ctx, l, o.Repo, o.PR, o.Head)
	override := p.AllowAdminOverride && gate.OverrideEligible()
	recoveryState, recoveryJob := "", ""
	if evidenceErr != nil && !override {
		var unavailable *admittedReviewReportError
		if !errors.As(evidenceErr, &unavailable) {
			return out, evidenceErr
		}
		recoveryState = "required"
		if o.Apply || o.requeueReview {
			recovery, created, recoveryErr := l.requestReviewRecovery(ctx, o.Repo, o.PR, o.Head, unavailable.admission.RunID, evidenceErr.Error(), now)
			if recoveryErr != nil {
				return out, fmt.Errorf("queue fresh review after report loss: %w", recoveryErr)
			}
			recoveryState, recoveryJob = "already_requested", recovery.JobID
			if created {
				recoveryState = "queued"
			}
		}
	}
	blockers := slices.Clone(gate.Blockers)
	blockers = append(blockers, mainDeployBlockers(ctx, o.Repo, run)...)
	if override {
		blockers = slices.DeleteFunc(blockers, func(b string) bool {
			return b == "GitHub does not report a clean, mergeable pull request" ||
				b == "GitHub review requirements are not satisfied" ||
				b == "no qualifying independent approval on the current head"
		})
	}
	if !slices.Contains(p.Branches, gate.Base) {
		blockers = append(blockers, "base branch "+gate.Base+" is not an approved merge target")
	}
	if !override {
		switch evidence {
		case "missing":
			blockers = append(blockers, "no clean admitted independent review at this head")
		case "stale":
			blockers = append(blockers, "admitted independent review is not at this head")
		case "findings":
			blockers = append(blockers, "admitted independent review still has unresolved findings")
		case "unavailable":
			reason := "admitted independent review report is missing or corrupt; one fresh review recovery is required"
			switch recoveryState {
			case "queued":
				reason = "admitted independent review report is missing or corrupt; fresh review queued as " + recoveryJob
			case "already_requested":
				reason = "admitted independent review report is missing or corrupt; bounded fresh review recovery already requested as " + recoveryJob
			}
			blockers = append(blockers, reason)
		}
	}
	if pauseReason != "" {
		blockers = append(blockers, "repository paused: "+pauseReason)
	}
	handoffState := ""
	if p.LinearHandoff {
		if p.LinearProfile == "" || p.LinearTeam == "" {
			return out, fmt.Errorf("linear_handoff requires linear_profile and linear_team in the merge policy (linear_owner is optional)")
		}
		issue, linked, lerr := checkLinearHandoffLink(ctx, p, o.Repo, o.PR, gate.HeadRefName)
		switch {
		case lerr != nil:
			blockers = append(blockers, "linear handoff: verification failed: "+lerr.Error())
		case !linked:
			blockers = append(blockers, "linear handoff: linked issue is not In Review with this PR attached (dispatch handoff pending)")
		default:
			handoffState = "linked:" + issue
		}
	}
	slices.Sort(blockers)
	ready := gate.Ready && len(blockers) == 0
	if override && len(blockers) == 0 {
		ready = true
	}
	recovery := recoveryState
	if recoveryJob != "" {
		recovery += ":" + recoveryJob
	}
	out = PRMergeReport{Repo: o.Repo, PR: o.PR, Head: gate.Head, Base: gate.Base,
		Ready: ready, NeedsReview: gate.NeedsReview || evidence == "unavailable",
		Approvals: gate.Approvals, Blockers: blockers, IndependentReview: evidence, ReviewRecovery: recovery,
		Reviewer: reviewer, Paused: pauseReason, AdminOverride: override,
		LinearHandoff:         handoffState,
		StaleChangesRequested: staleChanges, StaleReviewsDismissed: staleDismissed}
	key := mergeKey
	if receipt, found, err := noticeOutcome(ctx, l, scope, key); err != nil {
		return out, err
	} else if found {
		if !gitHubHead.MatchString(receipt) {
			return out, fmt.Errorf("merge already attempted; inspect the pull request and the ledger before retrying")
		}
		out.State, out.MergeCommit = "already_merged", receipt
		return out, nil
	}
	if !o.Apply {
		out.State = "preview"
		return out, nil
	}
	if len(blockers) > 0 {
		return out, fmt.Errorf("merge blocked: %s", strings.Join(blockers, "; "))
	}
	// Recheck the operator-controlled gates immediately before applying; the
	// GitHub gate and exact head are re-verified inside ProtectedMerge itself.
	now = time.Now()
	pauses, err = l.readPauses(ctx, now)
	if err != nil {
		return out, err
	}
	if reason, blocked := pauseBlockReason(pauses, PauseScopeRepository, o.Repo, now); blocked {
		return out, fmt.Errorf("merge refused: %s", reason)
	}
	if !override {
		evidence, _, err = mergeEvidence(ctx, l, o.Repo, o.PR, o.Head)
		if err != nil || evidence != "clean" {
			return out, fmt.Errorf("independent review evidence changed before the merge; rerun the preview")
		}
	}
	// The last GitHub read must be deploy status, after the final review
	// inspection. Do not consume a durable PR claim on a preflight refusal.
	beforeWrite := func() error {
		if pass.owner == "" || pass.attempted {
			return fmt.Errorf("merge requires an unused repository merge lock")
		}
		if busy := finalDeployBlockers(ctx, o.Repo, run); len(busy) > 0 {
			out.Ready, out.Blockers = false, busy
			return fmt.Errorf("merge blocked: %s", strings.Join(busy, "; "))
		}
		claimed, err := l.ClaimAction(ctx, scope, key, "controller", time.Now().Add(10*time.Minute))
		if err != nil {
			return err
		}
		if !claimed {
			return fmt.Errorf("merge already attempted; inspect the pull request and the ledger before retrying")
		}
		pass.attempted = true
		return nil
	}
	sha, err := protectedMergeWithAdmin(ctx, o.Repo, o.PR, o.Head, o.Bots, override, run, beforeWrite)
	if err != nil {
		if !pass.attempted {
			return out, err
		}
		return out, fmt.Errorf("merge unverified; claim retained for inspection: %w", err)
	}
	if ok, err := l.FinishAction(ctx, scope, key, "controller", sha); err != nil || !ok {
		return out, fmt.Errorf("merged %s but could not journal the receipt; inspect the ledger", sha)
	}
	_ = l.journalPerformance(ctx, prMergeOutcomeScope, fmt.Sprintf("merged:%s#%d", strings.ToLower(o.Repo), o.PR),
		performanceMerge{Repo: o.Repo, PR: o.PR, Head: o.Head, MergeCommit: sha, At: time.Now().UTC()}, time.Now())
	out.State, out.MergeCommit, out.Ready = "merged", sha, true
	return out, nil
}
