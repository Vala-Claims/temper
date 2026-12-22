package vcto

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// PRJob is a proposed action, not a reservation. Its ID excludes wall time so
// replaying a poll cannot ask the dispatch ledger for a second launch.
type PRJob struct {
	ID         string                   `json:"id"`
	Action     string                   `json:"action"`
	Number     int                      `json:"number"`
	Head       string                   `json:"head"`
	Previous   string                   `json:"previous,omitempty"`
	Sources    map[string]activityValue `json:"sources,omitempty"`
	ObservedAt time.Time                `json:"observed_at"`
}

func (j PRJob) key(repo string) string {
	j.ID = ""
	j.ObservedAt = time.Time{}
	data, _ := json.Marshal(j)
	return fmt.Sprintf("pr-%x", sha256.Sum256(append([]byte(strings.ToLower(repo)+"\x00"), data...)))
}

// fullReview uses the watcher's ordinary per-head key, never the delta's
// previous revision or a new timestamp. A replay must hit the same claim.
func (j PRJob) fullReview(repo string) PRJob {
	full := PRJob{Number: j.Number, Head: j.Head, Action: "review", ObservedAt: j.ObservedAt}
	full.ID = full.key(repo)
	return full
}

// reviewCandidates covers open heads that have no review event (including
// existing checkpoints). Never refresh an expired or pre-policy job with
// the timestamp of an unrelated change. The consumer owns no checkpoint writes.
func (c prCheckpoint) reviewCandidates() []PRJob {
	jobs := slices.Clone(c.Jobs)
	covered := make(map[int]bool)
	for _, j := range jobs {
		if (j.Action == "incremental" || j.Action == "review") && j.Head == c.PRs[j.Number].Head {
			covered[j.Number] = true
		}
	}
	for _, n := range sortedSnapshotNumbers(c.PRs) {
		p := c.PRs[n]
		if !covered[n] && p.State == "OPEN" && p.Items["draft"].State == "false" {
			j := PRJob{Number: n, Head: p.Head, ObservedAt: c.LastChange}
			jobs = append(jobs, j.fullReview(c.Repo))
		}
	}
	return jobs
}

func (j PRJob) current(p prSnapshot, now time.Time) bool {
	if j.ObservedAt.After(now) || now.Sub(j.ObservedAt) >= 24*time.Hour {
		return false
	}
	if j.Action == "reconcile" {
		return p.State == "MERGED" && (p.Head == "" || p.Head == j.Head)
	}
	if p.State != "OPEN" || p.Head != j.Head || p.Items["draft"].State != "false" {
		return false
	}
	// A conflict job is only current while the PR is still DIRTY. Once the
	// conflict is resolved (mergeability leaves DIRTY) or the head moves, the
	// job is superseded.
	if j.Action == "conflict" && p.Items["mergeability"].State != "DIRTY" {
		return false
	}
	if j.Action == "review" || j.Action == "incremental" || j.Action == "conflict" {
		return true
	}
	if j.Action == "remediate" && p.Items["decision"].State == "APPROVED" {
		return false
	}
	for k, v := range j.Sources {
		if live, ok := p.Items[k]; ok && live == v {
			return true
		}
	}
	return false
}

func prAction(e PRChange) string {
	switch e.Type {
	case "pr.opened", "pr.reopened":
		return "review"
	case "pr.merged":
		return "reconcile"
	case "head.updated":
		return "incremental"
	}
	if e.After == nil {
		return ""
	}
	switch e.Type {
	case "draft.updated":
		if e.After.State == "false" {
			return "review"
		}
	case "review.added", "review.updated", "decision.updated":
		if e.After.State == "CHANGES_REQUESTED" {
			return "remediate"
		}
	case "mergeability.updated":
		// Only DIRTY is a real merge conflict. BLOCKED means review/check
		// requirements are unmet, not a conflict, and must not dispatch a
		// conflict worker.
		if e.After.State == "DIRTY" {
			return "conflict"
		}
	case "comment.added", "inline.added":
		return "classify"
	case "check.added", "check.updated":
		switch e.After.Conclusion {
		case "FAILURE", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE":
			return "investigate"
		}
	case "status.added", "status.updated":
		if e.After.State == "ERROR" || e.After.State == "FAILURE" {
			return "investigate"
		}
	}
	return ""
}

func routePRs(r PRPoll, prs map[int]prSnapshot, old []PRJob) []PRJob {
	var jobs []PRJob
	seen := map[string]bool{}
	keep := func(j PRJob) {
		if !seen[j.ID] && j.current(prs[j.Number], r.ObservedAt) {
			jobs = append(jobs, j)
			seen[j.ID] = true
		}
	}
	for _, j := range old {
		keep(j)
	}
	groups := map[int]map[string]PRJob{}
	for _, e := range r.Changes {
		action := prAction(e)
		if action == "" {
			continue
		}
		if groups[e.Number] == nil {
			groups[e.Number] = map[string]PRJob{}
		}
		j, ok := groups[e.Number][action]
		if !ok {
			j = PRJob{Number: e.Number, Head: e.Head, Action: action, ObservedAt: r.ObservedAt, Sources: map[string]activityValue{}}
		}
		switch action {
		case "incremental":
			j.Previous = e.Before.State
		case "classify", "investigate", "remediate":
			kind, _, _ := strings.Cut(e.Type, ".")
			if e.ID != "" {
				kind += ":" + e.ID
			}
			j.Sources[kind] = *e.After
		}
		groups[e.Number][action] = j
	}
	for _, n := range slices.Sorted(maps.Keys(groups)) {
		group := groups[n]
		if _, full := group["review"]; full {
			delete(group, "incremental")
		}
		for _, action := range slices.Sorted(maps.Keys(group)) {
			j := group[action]
			j.ID = j.key(r.Repo)
			keep(j)
		}
	}
	// A CHANGES_REQUESTED decision can outlive the head it was submitted on
	// (GitHub keeps the old review active while the PR advances). The original
	// change-request event is gone from the change feed by then, so synthesize a
	// fresh full review and remediate job at the current head. Skipped when a
	// current remediate job already exists or the change request is ambiguous.
	for _, n := range sortedSnapshotNumbers(prs) {
		p := prs[n]
		if p.State != "OPEN" || p.Head == "" || p.Items["draft"].State != "false" || p.Items["decision"].State != "CHANGES_REQUESTED" {
			continue
		}
		reviewKey := ""
		var reviewValue activityValue
		count := 0
		for k, v := range p.Items {
			if strings.HasPrefix(k, "review:") && v.State == "CHANGES_REQUESTED" {
				count++
				reviewKey, reviewValue = k, v
			}
		}
		if count != 1 {
			continue
		}
		hasRemediate := slices.ContainsFunc(jobs, func(j PRJob) bool {
			return j.Number == n && j.Head == p.Head && j.Action == "remediate"
		})
		if hasRemediate {
			continue
		}
		hasReview := slices.ContainsFunc(jobs, func(j PRJob) bool {
			return j.Number == n && j.Head == p.Head && j.Action == "review"
		})
		if !hasReview {
			rv := PRJob{Number: n, Head: p.Head, Action: "review", ObservedAt: r.ObservedAt}
			rv.ID = rv.key(r.Repo)
			keep(rv)
		}
		rm := PRJob{Number: n, Head: p.Head, Action: "remediate", ObservedAt: r.ObservedAt,
			Sources: map[string]activityValue{reviewKey: reviewValue}}
		rm.ID = rm.key(r.Repo)
		keep(rm)
	}
	return jobs
}

func sortedSnapshotNumbers(prs map[int]prSnapshot) []int {
	out := make([]int, 0, len(prs))
	for n := range prs {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}
