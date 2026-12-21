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
	return jobs
}
