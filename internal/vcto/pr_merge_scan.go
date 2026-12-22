package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// OpenMergeOptions scans a repository's open pull requests through the same
// policy, review, evidence and admin-override gate as one explicit pr-merge.
type OpenMergeOptions struct {
	Repo   string
	DB     string
	Policy PRMergePolicy
	Bots   []string
	Apply  bool
	MaxPRs int
}

// GateOpenMerges evaluates open PRs in preview mode and, with Apply, merges
// only PRs whose full gate is Ready. Per-PR errors are reported in the result
// and never stop evaluation of the remaining PRs.
func GateOpenMerges(ctx context.Context, o OpenMergeOptions) ([]PRMergeReport, error) {
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "gh", args...).Output()
	}
	return gateOpenMerges(ctx, o, run)
}

type openMergePR struct {
	Number      int
	HeadRefOid  string
	BaseRefName string
	State       string
	IsDraft     bool
}

func gateOpenMerges(ctx context.Context, o OpenMergeOptions, run func(context.Context, ...string) ([]byte, error)) ([]PRMergeReport, error) {
	if _, err := Enroll([]string{o.Repo}, []string{"pr-merge"}); err != nil {
		return nil, err
	}
	if !o.Policy.AllowMerge || !strings.EqualFold(o.Policy.Repo, o.Repo) || len(o.Policy.Branches) == 0 {
		return nil, fmt.Errorf("require an enrolled repository, approved base branches and allow_merge")
	}
	max := o.MaxPRs
	if max <= 0 {
		max = 25
	}
	if max > 100 {
		max = 100
	}
	raw, err := run(ctx, "pr", "list", "-R", "github.com/"+o.Repo, "--state", "open", "--limit", strconv.Itoa(max), "--json", "number,headRefOid,baseRefName,isDraft,state")
	if err != nil {
		return nil, fmt.Errorf("list open pull requests: %w", err)
	}
	var headers []openMergePR
	if err := json.Unmarshal(raw, &headers); err != nil {
		return nil, fmt.Errorf("invalid open pull request list: %w", err)
	}
	reports := make([]PRMergeReport, 0, len(headers))
	for _, h := range headers {
		if h.Number < 1 || h.State != "OPEN" || h.IsDraft || !gitHubHead.MatchString(h.HeadRefOid) || h.BaseRefName == "" {
			continue
		}
		opts := PRMergeOptions{Repo: o.Repo, DB: o.DB, Head: h.HeadRefOid, PR: h.Number, Policy: o.Policy, Bots: o.Bots}
		preview, err := gateProtectedMerge(ctx, opts, run)
		if err != nil {
			reports = append(reports, PRMergeReport{Repo: o.Repo, PR: h.Number, Head: h.HeadRefOid, Base: h.BaseRefName, State: "error", Error: err.Error()})
			continue
		}
		if !o.Apply || !preview.Ready {
			if !preview.Ready && preview.State == "preview" {
				preview.State = "blocked"
			}
			reports = append(reports, preview)
			continue
		}
		opts.Apply = true
		merged, err := gateProtectedMerge(ctx, opts, run)
		if err != nil {
			preview.State = "error"
			preview.Error = err.Error()
			reports = append(reports, preview)
			continue
		}
		reports = append(reports, merged)
	}
	return reports, nil
}
