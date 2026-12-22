package vcto

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPRRouteCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.json")
	poll := func(page string) []PRJob {
		t.Helper()
		var b bytes.Buffer
		if err := pollPRs(t.Context(), "acme/demo", path, &b, activityFeed(t, page)); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var c prCheckpoint
		if err = json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		return c.Jobs
	}
	if len(poll(activityFixture)) != 0 {
		t.Fatal("baseline created jobs")
	}
	page := strings.NewReplacer(`"id":"C"`, `"id":"C2"`, `"id":"L"`, `"id":"L2"`, `"APPROVED"`, `"CHANGES_REQUESTED"`, `"PENDING"`, `"FAILURE"`, `"conclusion":null`, `"conclusion":"FAILURE"`).Replace(activityFixture)
	jobs := poll(page)
	var actions []string
	for _, j := range jobs {
		actions = append(actions, j.Action)
		if len(j.Sources) != 2 && j.Action != "remediate" {
			t.Fatal(j)
		}
	}
	if !slices.Equal(actions, []string{"classify", "investigate", "remediate"}) {
		t.Fatal(actions)
	}
	if again := poll(page); len(again) != len(jobs) || again[0].ID != jobs[0].ID {
		t.Fatal("replay")
	}
	pushed := strings.ReplaceAll(page, strings.Repeat("a", 40), strings.Repeat("b", 40))
	if next := poll(pushed); len(next) != 1 || next[0].Action != "incremental" || next[0].Previous != jobs[0].Head {
		t.Fatal(next)
	}
	draft := strings.Replace(pushed, `"isDraft":false`, `"isDraft":true`, 1)
	if len(poll(draft)) != 0 {
		t.Fatal("draft kept work")
	}
	if next := poll(pushed); len(next) != 1 || next[0].Action != "review" {
		t.Fatal(next)
	}
}

func TestPRRouteCoalescesDuplicateEvents(t *testing.T) {
	head := strings.Repeat("a", 40)
	now := time.Now().UTC()
	p := PRPoll{Repo: "demo/api", ObservedAt: now, Changes: []PRChange{
		{Type: "comment.added", Number: 1, Head: head, ID: "C1", After: &activityValue{UpdatedAt: "t1"}},
		{Type: "comment.added", Number: 1, Head: head, ID: "C1", After: &activityValue{UpdatedAt: "t2"}},
		{Type: "comment.added", Number: 1, Head: head, ID: "C2", After: &activityValue{UpdatedAt: "t2"}},
		{Type: "check.updated", Number: 1, Head: head, ID: "K1", After: &activityValue{Conclusion: "FAILURE"}},
		{Type: "check.updated", Number: 1, Head: head, ID: "K1", After: &activityValue{Conclusion: "FAILURE"}},
	}}
	prs := map[int]prSnapshot{1: {State: "OPEN", Head: head, Items: map[string]activityValue{
		"draft": {State: "false"}, "comment:C1": {UpdatedAt: "t2"}, "comment:C2": {UpdatedAt: "t2"},
		"check:K1": {Conclusion: "FAILURE"},
	}}}
	jobs := routePRs(p, prs, nil)
	var classify, investigate *PRJob
	for i := range jobs {
		switch jobs[i].Action {
		case "classify":
			classify = &jobs[i]
		case "investigate":
			investigate = &jobs[i]
		}
	}
	if classify == nil || len(classify.Sources) != 2 || classify.Sources["comment:C1"].UpdatedAt != "t2" {
		t.Fatalf("duplicate classify events not coalesced: %+v", jobs)
	}
	if investigate == nil || len(investigate.Sources) != 1 {
		t.Fatalf("duplicate investigate events not coalesced: %+v", jobs)
	}
	if len(routePRs(p, prs, jobs)) != 2 {
		t.Fatal("replayed coalesced jobs")
	}
}

func TestPRRouteLifecycle(t *testing.T) {
	head := strings.Repeat("b", 40)
	now := time.Now().UTC()
	p := PRPoll{Repo: "demo/api", ObservedAt: now, Changes: []PRChange{{Type: "pr.opened", Number: 1, Head: head}, {Type: "comment.added", Number: 1, Head: head, ID: "C", After: &activityValue{UpdatedAt: "x"}}}}
	prs := map[int]prSnapshot{1: {State: "OPEN", Head: head, Items: map[string]activityValue{"draft": {State: "false"}, "comment:C": {UpdatedAt: "x"}}}}
	jobs := routePRs(p, prs, nil)
	if len(jobs) != 2 {
		t.Fatal(jobs)
	}
	if len(routePRs(p, prs, jobs)) != 2 {
		t.Fatal("duplicate jobs")
	}
	if len(routePRs(PRPoll{ObservedAt: now.Add(25 * time.Hour)}, prs, jobs)) != 0 {
		t.Fatal("expired work retained")
	}
	prs[1] = prSnapshot{State: "CLOSED"}
	if len(routePRs(p, prs, jobs)) != 0 {
		t.Fatal("closed work")
	}
	prs[1] = prSnapshot{State: "MERGED"}
	p.Changes = append(p.Changes, PRChange{Type: "pr.merged", Number: 1, Head: head})
	if next := routePRs(p, prs, jobs); len(next) != 1 || next[0].Action != "reconcile" {
		t.Fatal(next)
	}
}

func TestPRActionConflictOnlyOnDirty(t *testing.T) {
	head := strings.Repeat("a", 40)
	// Only DIRTY is a real merge conflict. BLOCKED means review/check
	// requirements are unmet, not a conflict, and must not dispatch a worker.
	for _, state := range []string{"DIRTY", "BLOCKED", "CLEAN", "HAS_HOOKS", "UNKNOWN", "UNSTABLE", "DRAFT"} {
		got := prAction(PRChange{Type: "mergeability.updated", Number: 1, Head: head, After: &activityValue{State: state}})
		want := ""
		if state == "DIRTY" {
			want = "conflict"
		}
		if got != want {
			t.Fatalf("mergeability %s: got %q want %q", state, got, want)
		}
	}
	// A missing After must not panic or route.
	if got := prAction(PRChange{Type: "mergeability.updated", Number: 1, Head: head}); got != "" {
		t.Fatalf("nil After routed %q", got)
	}
}

func TestPRJobConflictCurrent(t *testing.T) {
	head := strings.Repeat("a", 40)
	now := time.Now().UTC()
	j := PRJob{Action: "conflict", Number: 1, Head: head, ObservedAt: now}
	open := func(mergeability string) prSnapshot {
		return prSnapshot{State: "OPEN", Head: head, Items: map[string]activityValue{"draft": {State: "false"}, "mergeability": {State: mergeability}}}
	}
	if !j.current(open("DIRTY"), now) {
		t.Fatal("conflict job not current while DIRTY")
	}
	// Resolved (head pushed) or mergeability left DIRTY: superseded.
	if j.current(open("CLEAN"), now) {
		t.Fatal("conflict job current after resolution")
	}
	if j.current(open("BLOCKED"), now) {
		t.Fatal("conflict job current on BLOCKED")
	}
	if j.current(prSnapshot{State: "OPEN", Head: strings.Repeat("b", 40), Items: map[string]activityValue{"draft": {State: "false"}, "mergeability": {State: "DIRTY"}}}, now) {
		t.Fatal("conflict job current on new head")
	}
	if j.current(prSnapshot{State: "MERGED", Head: head}, now) {
		t.Fatal("conflict job current on merged PR")
	}
}

func TestPRRouteRecreatesReviewAndRemediateAtNewHead(t *testing.T) {
	headA := strings.Repeat("a", 40)
	headB := strings.Repeat("b", 40)
	now := time.Now().UTC()
	snap := func(head string) map[int]prSnapshot {
		return map[int]prSnapshot{7: {State: "OPEN", Head: head, Items: map[string]activityValue{
			"draft": {State: "false"}, "decision": {State: "CHANGES_REQUESTED"},
			"review:R1": {State: "CHANGES_REQUESTED", UpdatedAt: "2026-12-22T08:24:03Z"},
		}}}
	}
	actions := func(jobs []PRJob) map[string]PRJob {
		out := map[string]PRJob{}
		for _, j := range jobs {
			out[j.Action] = j
		}
		return out
	}
	jobs := routePRs(PRPoll{Repo: "demo/api", ObservedAt: now}, snap(headA), nil)
	got := actions(jobs)
	if len(jobs) != 2 || got["review"].Head != headA || got["remediate"].Head != headA || got["remediate"].Sources["review:R1"].UpdatedAt != "2026-12-22T08:24:03Z" {
		t.Fatalf("initial synthetic jobs = %+v", jobs)
	}
	if replay := routePRs(PRPoll{Repo: "demo/api", ObservedAt: now.Add(30 * time.Second)}, snap(headA), jobs); len(replay) != 2 {
		t.Fatalf("replay duplicated jobs: %+v", replay)
	}
	// Head moves without a new review event; the old jobs are dropped and a
	// fresh review + remediate pair is synthesized at the new head.
	moved := routePRs(PRPoll{Repo: "demo/api", ObservedAt: now.Add(time.Minute)}, snap(headB), jobs)
	got = actions(moved)
	if len(moved) != 2 || got["review"].Head != headB || got["remediate"].Head != headB {
		t.Fatalf("moved head jobs = %+v", moved)
	}
}
