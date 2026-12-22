package vcto

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ReviewNotice describes a notification outcome; only verified posts have a permalink.
type ReviewNotice struct {
	State     string `json:"state"`
	Permalink string `json:"permalink,omitempty"`
}

type slackReceipt struct{ TS, Permalink, Channel string }

type reviewPoster func(context.Context, string, string, string) (slackReceipt, error)

// NotifyReview requests review or sends a single delayed reply in the request thread.
func NotifyReview(ctx context.Context, ledger *Ledger, gate ReviewGate, channel, reviewer, token string, escalateAfter time.Duration) (ReviewNotice, error) {
	if token == "" {
		return ReviewNotice{}, fmt.Errorf("SLACK_BOT_TOKEN is required")
	}
	return notifyReview(ctx, ledger, gate, channel, reviewer, time.Now(), escalateAfter, newSlackReviewPoster(token))
}

func notifyReview(ctx context.Context, ledger *Ledger, gate ReviewGate, channel, reviewer string, now time.Time, delay time.Duration, post reviewPoster) (ReviewNotice, error) {
	scope, err := Enroll([]string{gate.Repo}, []string{"review-slack"})
	if err != nil {
		return ReviewNotice{}, err
	}
	if gate.Number < 1 || !gitHubHead.MatchString(gate.Head) || !slackChannel.MatchString(channel) || !slackUser.MatchString(reviewer) || delay < 0 {
		return ReviewNotice{}, fmt.Errorf("invalid review target, Slack IDs, or escalation delay")
	}
	if !gate.NeedsReview || gate.Ready || len(gate.Approvals) > 0 {
		return ReviewNotice{State: "not_needed"}, nil
	}
	key := fmt.Sprintf("slack:%d:%s", gate.Number, gate.Head)
	outcome, found, err := noticeOutcome(ctx, ledger, scope, key)
	if err != nil {
		return ReviewNotice{}, err
	}
	thread := ""
	text := fmt.Sprintf("<@%s> Independent review requested: https://github.com/%s/pull/%d (head `%s`). Record your review in GitHub.", reviewer, gate.Repo, gate.Number, gate.Head)
	if found {
		if outcome == "" {
			return ReviewNotice{State: "verification_required"}, nil
		}
		var prior slackReceipt
		if json.Unmarshal([]byte(outcome), &prior) != nil || !slackTimestamp.MatchString(prior.TS) {
			return ReviewNotice{}, fmt.Errorf("invalid saved Slack receipt")
		}
		if prior.Channel != channel {
			return ReviewNotice{}, fmt.Errorf("review request already exists in a different Slack channel")
		}
		postedAt, err := slackTime(prior.TS)
		if err != nil {
			return ReviewNotice{}, err
		}
		if delay == 0 || now.Before(postedAt.Add(delay)) {
			return ReviewNotice{State: "already_sent", Permalink: prior.Permalink}, nil
		}
		key += ":escalation"
		thread = prior.TS
		text = fmt.Sprintf("<@%s> Review is still outstanding for this commit. Please review in GitHub or hand off to another reviewer.", reviewer)
	}
	claimed, err := ledger.ClaimAction(ctx, scope, key, "slack", now.Add(time.Minute))
	if err != nil {
		return ReviewNotice{}, err
	}
	if !claimed {
		outcome, _, err := noticeOutcome(ctx, ledger, scope, key)
		if err != nil {
			return ReviewNotice{}, err
		}
		if outcome == "" {
			return ReviewNotice{State: "verification_required"}, nil
		}
		var prior slackReceipt
		if json.Unmarshal([]byte(outcome), &prior) != nil {
			return ReviewNotice{}, fmt.Errorf("invalid saved Slack receipt")
		}
		if prior.Channel != channel {
			return ReviewNotice{}, fmt.Errorf("review request already exists in a different Slack channel")
		}
		state := "already_sent"
		if thread != "" {
			state = "already_escalated"
		}
		return ReviewNotice{State: state, Permalink: prior.Permalink}, nil
	}
	receipt, err := post(ctx, channel, text, thread)
	if err != nil {
		return ReviewNotice{}, fmt.Errorf("Slack delivery not verified; claim retained to prevent a duplicate: %w", err)
	}
	if !slackTimestamp.MatchString(receipt.TS) || receipt.Permalink == "" {
		return ReviewNotice{}, fmt.Errorf("missing Slack verification receipt; claim retained")
	}
	receipt.Channel = channel
	data, err := json.Marshal(receipt)
	if err != nil {
		return ReviewNotice{}, err
	}
	ok, err := ledger.FinishAction(ctx, scope, key, "slack", string(data))
	if err != nil || !ok {
		return ReviewNotice{}, fmt.Errorf("could not record verified Slack receipt (inspect message %s): %v", receipt.Permalink, err)
	}
	state := "sent"
	if thread != "" {
		state = "escalated"
	}
	return ReviewNotice{State: state, Permalink: receipt.Permalink}, nil
}

func noticeOutcome(ctx context.Context, l *Ledger, scope Enrollment, key string) (string, bool, error) {
	var result string
	err := l.db.QueryRowContext(ctx, `SELECT outcome FROM action_journal WHERE scope=? AND action_key=?`, scope.key(), key).Scan(&result)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return result, err == nil, err
}

// ProtectedMerge squashes only a ready PR at the operator's approved head, without bypass.
func ProtectedMerge(ctx context.Context, repo string, number int, head string, bots []string) (string, error) {
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "gh", args...).Output()
	}
	return protectedMerge(ctx, repo, number, head, bots, run)
}

func protectedMerge(ctx context.Context, repo string, number int, head string, bots []string, run func(context.Context, ...string) ([]byte, error)) (string, error) {
	return protectedMergeWithAdmin(ctx, repo, number, head, bots, false, run, nil)
}

// protectedMergeWithAdmin executes the protected squash merge. When admin is
// true it passes --admin only after the caller opted into the override and the
// gate's override conditions remain true; the head is always pinned.
func protectedMergeWithAdmin(ctx context.Context, repo string, number int, head string, bots []string, admin bool, run ghRunner, beforeWrite func() error) (string, error) {
	if !gitHubHead.MatchString(head) {
		return "", fmt.Errorf("an exact expected head SHA is required")
	}
	gate, err := inspectReviewGate(ctx, repo, number, bots, run)
	if err != nil {
		return "", err
	}
	if gate.Head != head {
		return "", fmt.Errorf("current PR head differs from expected head")
	}
	if admin {
		if !gate.OverrideEligible() {
			return "", fmt.Errorf("merge override blocked: %s", strings.Join(gate.Blockers, "; "))
		}
	} else if !gate.Ready {
		return "", fmt.Errorf("merge blocked: %s", strings.Join(gate.Blockers, "; "))
	}
	n := strconv.Itoa(number)
	args := []string{"pr", "merge", n, "-R", "github.com/" + repo, "--squash", "--match-head-commit", head}
	if admin {
		args = append(args, "--admin")
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			return "", err
		}
	}
	_, mergeErr := run(ctx, args...)
	raw, err := run(ctx, "pr", "view", n, "-R", "github.com/"+repo, "--json", "number,state,headRefOid,mergedAt,mergeCommit")
	var result struct {
		Number            int
		State, HeadRefOid string
		MergedAt          time.Time
		MergeCommit       struct{ OID string }
	}
	if err == nil && json.Unmarshal(raw, &result) == nil && result.Number == number && result.State == "MERGED" && result.HeadRefOid == head && !result.MergedAt.IsZero() && gitHubHead.MatchString(result.MergeCommit.OID) {
		return result.MergeCommit.OID, nil
	}
	if mergeErr != nil {
		return "", fmt.Errorf("GitHub did not confirm the protected merge: %w", mergeErr)
	}
	if err != nil {
		return "", fmt.Errorf("could not verify merge; inspect the PR before retrying: %w", err)
	}
	return "", fmt.Errorf("GitHub has not confirmed a merge of the expected head; inspect the PR or merge queue before retrying")
}
