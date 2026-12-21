package vcto

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func (o ClosureOptions) validateMerge() error {
	if o.MergedPR == 0 && o.MergeSHA == "" && !o.AuthorizeMergedClose {
		return nil
	}
	if o.MergedPR < 1 || !mergeCommitPattern.MatchString(o.MergeSHA) {
		return fmt.Errorf("merged closure requires a positive --merged-pr and full lowercase --merge-sha")
	}
	if o.Apply != o.AuthorizeMergedClose {
		return fmt.Errorf("merged closure requires --apply and --authorize-merged-close together")
	}
	if o.Observe == nil {
		return fmt.Errorf("merged closure requires a live deployment observer")
	}
	return nil
}

func (r closureIssue) sameRevision(want closureIssue) bool {
	return r.UUID == want.UUID && r.UpdatedAt.Equal(want.UpdatedAt) && r.Status == want.Status && r.StatusType == want.StatusType
}

func (r closureIssue) sameTarget(want closureIssue) bool {
	return r.ID == want.ID && r.TeamID == want.TeamID && r.AssigneeID == want.AssigneeID && r.ArchivedAt.IsZero()
}

// verifyMergedPR is deliberately single-PR: every required target must be
// covered by this authorization. Never silently drop another change.
func (out *ClosureReport) verifyMergedPR(ctx context.Context, o ClosureOptions, b acceptanceBundle, clock func() time.Time) error {
	for _, c := range b.Changes {
		if !strings.EqualFold(c.Repo, o.Repo) || c.PR != o.MergedPR || c.Revision != o.MergeSHA {
			return fmt.Errorf("bundle change %s#%d / %s does not match the pinned repository, PR and merge SHA", c.Repo, c.PR, c.Target)
		}
	}
	ev, err := fetchMergeEvidence(ctx, o.Repo, o.MergedPR, "")
	if err != nil {
		return fmt.Errorf("read GitHub merge: %w", err)
	}
	if len(ev.Missing) > 0 {
		return fmt.Errorf("missing GitHub evidence: %s", strings.Join(ev.Missing, "; "))
	}
	if !ev.Merged || ev.MergeSHA != o.MergeSHA || !mergeCommitPattern.MatchString(ev.Head) {
		return fmt.Errorf("GitHub did not confirm the pinned merge SHA and PR head")
	}
	if mergeBranchIssue(ev.HeadRef) != o.Issue {
		return fmt.Errorf("merged branch does not uniquely link to %s", o.Issue)
	}
	if ev.unsafeChecks {
		return fmt.Errorf("GitHub checks are incomplete or unsuccessful")
	}
	merged, err := time.Parse(time.RFC3339Nano, ev.MergedAt)
	if err != nil || merged.IsZero() || merged.After(clock()) {
		return fmt.Errorf("missing or invalid GitHub merge time")
	}
	for _, run := range b.Runs {
		if run.Before.At.Before(merged) {
			return fmt.Errorf("acceptance observations for %s predate the merge", run.Before.Target)
		}
	}
	for _, c := range b.Changes {
		start := clock()
		live, err := o.Observe(ctx, c.Target)
		if err != nil {
			return fmt.Errorf("observe deployment %s: %w", c.Target, err)
		}
		if live.Target != c.Target || live.Revision != o.MergeSHA || live.At.Before(start) || live.At.After(clock()) {
			return fmt.Errorf("live deployment for %s is stale or does not match the pinned merge SHA", c.Target)
		}
		out.Deployments = append(out.Deployments, live)
	}
	return nil
}
