package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"time"
)

// SchedulePRReport records the observed action for one pull request.
type SchedulePRReport struct {
	Number      int      `json:"number"`
	Head        string   `json:"head"`
	Action      string   `json:"action"`
	State       string   `json:"state,omitempty"`
	Blockers    []string `json:"blockers,omitempty"`
	Permalink   string   `json:"permalink,omitempty"`
	MergeCommit string   `json:"merge_commit,omitempty"`
	Error       string   `json:"error,omitempty"`
}

// ScheduleReport is the per-repo rollup returned by the review scheduler.
type ScheduleReport struct {
	Repo string             `json:"repo"`
	Mode string             `json:"mode"`
	PRs  []SchedulePRReport `json:"prs"`
}

// ScheduleOptions controls one scheduler pass over an enrolled repository.
type ScheduleOptions struct {
	Repo            string
	TrustedBots     []string
	Channel         string
	Reviewer        string
	LedgerPath      string
	SlackToken      string
	EscalateAfter   time.Duration
	MaxPRs          int
	Apply           bool
	MergeAuthorized bool
}

type schedulePRHeader struct {
	Number      int    `json:"number"`
	HeadRefOid  string `json:"headRefOid"`
	BaseRefName string `json:"baseRefName"`
	IsDraft     bool   `json:"isDraft"`
	State       string `json:"state"`
}

// ScheduleReviews performs one scheduling pass over an enrolled repository:
// lists open PRs, inspects each review gate, and in --apply mode posts a
// review request or completes a protected merge for eligible PRs. Preview
// mode is read-only and does not require a Slack token or ledger.
func ScheduleReviews(ctx context.Context, opts ScheduleOptions) (ScheduleReport, error) {
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "gh", args...).Output()
	}
	if !opts.Apply {
		return scheduleReviews(ctx, opts, time.Now(), run, nil, newSlackReviewPoster)
	}
	ledger, err := OpenLedger(ctx, opts.LedgerPath)
	if err != nil {
		return ScheduleReport{}, err
	}
	defer ledger.Close()
	return scheduleReviews(ctx, opts, time.Now(), run, ledger, newSlackReviewPoster)
}

func scheduleReviews(
	ctx context.Context,
	opts ScheduleOptions,
	now time.Time,
	run func(context.Context, ...string) ([]byte, error),
	ledger *Ledger,
	newPoster func(string) reviewPoster,
) (ScheduleReport, error) {
	if _, err := Enroll([]string{opts.Repo}, []string{"schedule"}); err != nil {
		return ScheduleReport{}, err
	}
	if opts.MaxPRs <= 0 {
		opts.MaxPRs = 25
	}
	if opts.MaxPRs > 100 {
		opts.MaxPRs = 100
	}
	mode := "preview"
	if opts.Apply {
		mode = "apply"
	}
	report := ScheduleReport{Repo: opts.Repo, Mode: mode, PRs: []SchedulePRReport{}}
	if opts.Apply {
		if !slackChannel.MatchString(opts.Channel) || !slackUser.MatchString(opts.Reviewer) {
			return report, fmt.Errorf("--channel and --reviewer with valid Slack IDs are required when --apply is set")
		}
		if opts.SlackToken == "" {
			return report, fmt.Errorf("SLACK_BOT_TOKEN is required when --apply is set")
		}
		if opts.EscalateAfter < 0 {
			return report, fmt.Errorf("--escalate-after must be non-negative")
		}
		if ledger == nil {
			return report, fmt.Errorf("a shared ledger is required when --apply is set")
		}
	}
	raw, err := run(ctx, "pr", "list", "-R", "github.com/"+opts.Repo, "--state", "open", "--limit", strconv.Itoa(opts.MaxPRs), "--json", "number,headRefOid,baseRefName,isDraft,state")
	if err != nil {
		return report, fmt.Errorf("list pull requests: %w", err)
	}
	var headers []schedulePRHeader
	if err := json.Unmarshal(raw, &headers); err != nil {
		return report, fmt.Errorf("invalid pull request list: %w", err)
	}
	sort.Slice(headers, func(i, j int) bool { return headers[i].Number < headers[j].Number })
	for _, h := range headers {
		item := SchedulePRReport{Number: h.Number, Head: h.HeadRefOid}
		if h.Number < 1 || !gitHubHead.MatchString(h.HeadRefOid) || h.State != "OPEN" || h.IsDraft {
			item.Action = "skipped"
			item.State = "not_open_for_review"
			report.PRs = append(report.PRs, item)
			continue
		}
		gate, err := inspectReviewGate(ctx, opts.Repo, h.Number, opts.TrustedBots, run)
		if err != nil {
			item.Action = "error"
			item.Error = err.Error()
			report.PRs = append(report.PRs, item)
			continue
		}
		item.Head = gate.Head
		item.Blockers = gate.Blockers
		switch {
		case gate.Ready:
			item.Action = "merge"
			if !opts.Apply {
				item.State = "would_merge"
				break
			}
			if !opts.MergeAuthorized {
				item.State = "merge_not_authorized"
				break
			}
			sha, err := protectedMerge(ctx, opts.Repo, gate.Number, gate.Head, opts.TrustedBots, run)
			if err != nil {
				item.Action = "error"
				item.Error = err.Error()
				break
			}
			item.State = "merged"
			item.MergeCommit = sha
		case gate.NeedsReview:
			item.Action = "notify"
			if !opts.Apply {
				item.State = "would_notify"
				break
			}
			notice, err := notifyReview(ctx, ledger, gate, opts.Channel, opts.Reviewer, now, opts.EscalateAfter, newPoster(opts.SlackToken))
			if err != nil {
				item.Action = "error"
				item.Error = err.Error()
				break
			}
			item.State = notice.State
			item.Permalink = notice.Permalink
		default:
			item.Action = "skipped"
			item.State = "blocked"
		}
		report.PRs = append(report.PRs, item)
	}
	return report, nil
}
