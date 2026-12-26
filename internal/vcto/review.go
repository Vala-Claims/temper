package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var gitHubHead = regexp.MustCompile(`^[a-f0-9]{40}$`)

type reviewPR struct {
	Number                                                                                   int
	HeadRefOid, HeadRefName, BaseRefName, State, MergeStateStatus, ReviewDecision, Mergeable string
	IsDraft                                                                                  bool
	Author                                                                                   struct{ Login string }
}

type githubReview struct {
	ID          int64
	NodeID      string `json:"node_id"`
	State       string
	Commit      string    `json:"commit_id"`
	Association string    `json:"author_association"`
	Submitted   time.Time `json:"submitted_at"`
	User        struct{ Login, Type string }
}

type requiredCheck struct{ Name, Bucket, State, Workflow string }

// ReviewGate reports observed readiness, not authorization to merge.
type ReviewGate struct {
	Repo                    string   `json:"repo"`
	Number                  int      `json:"number"`
	Head                    string   `json:"head"`
	HeadRefName             string   `json:"head_ref_name,omitempty"`
	Base                    string   `json:"base"`
	Ready                   bool     `json:"ready"`
	NeedsReview             bool     `json:"needs_review"`
	Approvals               []string `json:"current_head_approvals"`
	Blockers                []string `json:"blockers"`
	Reviewed                bool     `json:"reviewed"`
	Mergeable               bool     `json:"mergeable"`
	ChecksGreen             bool     `json:"checks_green"`
	ChangesRequested        bool     `json:"changes_requested,omitempty"`
	CurrentChangesRequested bool     `json:"current_changes_requested,omitempty"`
	StaleChangesRequested   []string `json:"stale_changes_requested,omitempty"`
	staleReviewIDs          []string
	// AgentCommit marks a PR carrying a commit a trusted-fix agent pushed. A
	// person must merge it.
	AgentCommit bool `json:"agent_commit,omitempty"`
}

// OverrideEligible reports whether the operator-configured admin override
// conditions hold: the PR is mergeable with no conflict, all required checks
// passed, at least one non-author review exists at the current head, and no
// unresolved change request remains. It never grants permission by itself.
func (g ReviewGate) OverrideEligible() bool {
	return g.Mergeable && g.ChecksGreen && g.Reviewed && !g.ChangesRequested && !g.AgentCommit
}

// InspectReviewGate reads GitHub only; it never posts, approves, or merges.
func InspectReviewGate(ctx context.Context, repo string, number int, trustedBots []string) (ReviewGate, error) {
	return inspectReviewGate(ctx, repo, number, trustedBots, func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "gh", args...).Output()
	})
}

func inspectReviewGate(ctx context.Context, repo string, number int, bots []string, run func(context.Context, ...string) ([]byte, error)) (ReviewGate, error) {
	if _, err := Enroll([]string{repo}, []string{"review"}); err != nil {
		return ReviewGate{}, err
	}
	if number < 1 {
		return ReviewGate{}, fmt.Errorf("PR number must be positive")
	}
	agentCommit := false
	read := func() (reviewPR, error) {
		var p reviewPR
		raw, err := run(ctx, "pr", "view", strconv.Itoa(number), "-R", "github.com/"+repo, "--json", "number,headRefOid,headRefName,baseRefName,state,mergeStateStatus,reviewDecision,mergeable,isDraft,author,commits")
		if err != nil {
			return p, fmt.Errorf("read pull request: %w", err)
		}
		if json.Unmarshal(raw, &p) != nil || p.Number != number || !gitHubHead.MatchString(p.HeadRefOid) || p.Author.Login == "" || p.BaseRefName == "" {
			return p, fmt.Errorf("invalid or incomplete pull request metadata")
		}
		var history struct {
			Commits []struct{ MessageBody string }
		}
		if json.Unmarshal(raw, &history) != nil {
			return p, fmt.Errorf("invalid pull request commits")
		}
		// GitHub returns at most 100 commits here; a longer history cannot be
		// cleared, so it also needs a person.
		agentCommit = len(history.Commits) >= 100
		for _, c := range history.Commits {
			agentCommit = agentCommit || strings.Contains(c.MessageBody, agentFixTrailer)
		}
		return p, nil
	}
	p, err := read()
	if err != nil {
		return ReviewGate{}, err
	}
	result := ReviewGate{Repo: repo, Number: number, Head: p.HeadRefOid, HeadRefName: p.HeadRefName, Base: p.BaseRefName, Approvals: []string{}, Blockers: []string{}}
	if p.State != "OPEN" || p.IsDraft {
		result.Blockers = append(result.Blockers, "pull request is not open and ready for review")
		return result, nil
	}
	raw, err := run(ctx, "api", "--hostname", "github.com", "--paginate", "--slurp", fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", repo, number))
	if err != nil {
		return ReviewGate{}, fmt.Errorf("read review history: %w", err)
	}
	var pages [][]githubReview
	if json.Unmarshal(raw, &pages) != nil || len(pages) == 0 {
		return ReviewGate{}, fmt.Errorf("invalid review history")
	}
	var reviews []githubReview
	for _, page := range pages {
		if page == nil {
			return ReviewGate{}, fmt.Errorf("invalid review page")
		}
		reviews = append(reviews, page...)
	}
	checkRaw, checkErr := run(ctx, "pr", "checks", strconv.Itoa(number), "-R", "github.com/"+repo, "--required", "--json", "name,bucket,state,workflow")
	var checks []requiredCheck
	if checkErr != nil || json.Unmarshal(checkRaw, &checks) != nil || len(checks) == 0 {
		// Repository rulesets may not declare required status checks. In that
		// case --required errors or returns nothing; fall back to all checks so
		// a green PR is not permanently blocked as "required checks missing".
		checkRaw, checkErr = run(ctx, "pr", "checks", strconv.Itoa(number), "-R", "github.com/"+repo, "--json", "name,bucket,state,workflow")
		checks = nil
		if checkErr != nil || json.Unmarshal(checkRaw, &checks) != nil {
			checks = nil
		}
	}
	last, err := read()
	if err != nil {
		return ReviewGate{}, err
	}
	if last != p {
		result.Blockers = append(result.Blockers, "pull request state or revision changed during inspection; rerun")
		return result, nil
	}
	evaluateReviewGate(&result, p, reviews, checks, bots)
	if agentCommit {
		result.AgentCommit, result.Ready = true, false
		result.Blockers = append(result.Blockers, "pull request has a commit pushed by a trusted-fix agent (or too many commits to check); a person must merge it")
	}
	return result, nil
}

func evaluateReviewGate(out *ReviewGate, p reviewPR, reviews []githubReview, checks []requiredCheck, bots []string) {
	out.Mergeable = p.Mergeable == "MERGEABLE" && (p.MergeStateStatus == "CLEAN" || p.MergeStateStatus == "BLOCKED")
	if p.MergeStateStatus != "CLEAN" || p.Mergeable != "MERGEABLE" {
		out.Blockers = append(out.Blockers, "GitHub does not report a clean, mergeable pull request")
	}
	if p.ReviewDecision != "APPROVED" {
		out.Blockers = append(out.Blockers, "GitHub review requirements are not satisfied")
	}
	latest := map[string]githubReview{}
	reviewedHead := false
	for _, r := range reviews {
		login := strings.ToLower(r.User.Login)
		if login == "" || strings.EqualFold(login, p.Author.Login) || r.Submitted.IsZero() {
			continue
		}
		if r.Commit == p.HeadRefOid && (r.State == "APPROVED" || r.State == "COMMENTED" || r.State == "CHANGES_REQUESTED") {
			reviewedHead = true
		}
		switch r.State {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
		default:
			continue
		}
		if old, ok := latest[login]; !ok || r.Submitted.After(old.Submitted) || r.Submitted.Equal(old.Submitted) && r.ID > old.ID {
			latest[login] = r
		}
	}
	out.Reviewed = reviewedHead
	changesRequested := p.ReviewDecision == "CHANGES_REQUESTED"
	currentChangesRequested := false
	for login, r := range latest {
		if r.State == "CHANGES_REQUESTED" {
			changesRequested = true
			if r.Commit != "" && r.Commit != p.HeadRefOid {
				out.StaleChangesRequested = append(out.StaleChangesRequested, login)
				if r.NodeID != "" {
					out.staleReviewIDs = append(out.staleReviewIDs, r.NodeID)
				}
			} else {
				currentChangesRequested = true
			}
			out.Blockers = append(out.Blockers, "unresolved changes requested by "+login)
			continue
		}
		if r.State != "APPROVED" || r.Commit != p.HeadRefOid {
			continue
		}
		if r.User.Type == "Bot" {
			if !slices.ContainsFunc(bots, func(s string) bool { return strings.EqualFold(s, login) }) {
				continue
			}
		} else if r.User.Type != "User" || strings.HasSuffix(login, "[bot]") || !slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, r.Association) {
			continue
		}
		out.Approvals = append(out.Approvals, login)
	}
	out.ChangesRequested = changesRequested
	out.CurrentChangesRequested = currentChangesRequested
	slices.Sort(out.StaleChangesRequested)
	slices.Sort(out.staleReviewIDs)
	slices.Sort(out.Approvals)
	out.NeedsReview = len(out.Approvals) == 0 && !changesRequested
	if len(out.Approvals) == 0 {
		out.Blockers = append(out.Blockers, "no qualifying independent approval on the current head")
	}
	checksGreen := len(checks) > 0
	if len(checks) == 0 {
		out.Blockers = append(out.Blockers, "required checks missing or unavailable")
	}
	for _, c := range checks {
		ok := c.Bucket == "pass" && (c.State == "SUCCESS" || c.State == "NEUTRAL" || c.State == "SKIPPED")
		ok = ok || (c.Bucket == "skipping" && c.State == "SKIPPED")
		if c.Name == "" || !ok {
			checksGreen = false
			out.Blockers = append(out.Blockers, "required check is not successful: "+c.Name)
		}
	}
	out.ChecksGreen = checksGreen
	slices.Sort(out.Blockers)
	out.Ready = len(out.Blockers) == 0
}
