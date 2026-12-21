package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const activityFixture = `{"data":{"repository":{"id":"R","nameWithOwner":"acme/demo","pullRequests":{"pageInfo":{"hasNextPage":false},"nodes":[{
 "id":"P","number":3,"headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","state":"OPEN","isDraft":false,"title":"Private title","baseRefName":"main","mergeStateStatus":"CLEAN","reviewDecision":null,
 "comments":{"nodes":[{"id":"C","updatedAt":"2026-12-17T06:00:00Z"}],"pageInfo":{"hasNextPage":false}},
 "reviews":{"nodes":[{"id":"V","updatedAt":"2026-12-17T06:00:00Z","state":"APPROVED"}],"pageInfo":{"hasNextPage":false}},
 "reviewThreads":{"nodes":[{"id":"T","isResolved":false,"comments":{"nodes":[{"id":"L","updatedAt":"2026-12-17T06:00:00Z"}],"pageInfo":{"hasNextPage":false}}}],"pageInfo":{"hasNextPage":false}},
 "commits":{"nodes":[{"commit":{"oid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","statusCheckRollup":{"id":"S","state":"PENDING","contexts":{"nodes":[{"__typename":"CheckRun","id":"K","name":"CI","status":"IN_PROGRESS","conclusion":null},{"__typename":"StatusContext","id":"B","context":"build","state":"PENDING"}],"pageInfo":{"hasNextPage":false}}}}}]}
}]}}}}`

func activityFeed(t *testing.T, pages ...string) activityRun {
	t.Helper()
	return func(_ context.Context, args ...string) ([]byte, error) {
		if len(pages) == 0 || !slices.Equal(args[:4], []string{"api", "graphql", "--hostname", "github.com"}) || strings.Contains(strings.Join(args, " "), "mutation") {
			t.Fatalf("unexpected query: %v", args)
		}
		page := pages[0]
		pages = pages[1:]
		return []byte(page), nil
	}
}

func TestActivityPagination(t *testing.T) {
	first := strings.Replace(activityFixture, `"hasNextPage":false`, `"hasNextPage":true,"endCursor":"next"`, 2)
	second := `{"data":{"node":{"id":"R","page":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}}`
	third := `{"data":{"node":{"id":"P","page":{"nodes":[{"id":"C2","updatedAt":"2026-12-17T06:01:00Z"}],"pageInfo":{"hasNextPage":false}}}}}`
	got, err := readActivity(t.Context(), "acme/demo", nil, activityFeed(t, first, second, third))
	if err != nil || len(got) != 1 || got[3].Items["comment:C2"].UpdatedAt == "" {
		t.Fatalf("missing nested page: %+v %v", got, err)
	}
}

func TestPRWatchCommentAndCheckIdentity(t *testing.T) {
	// The count is unchanged: one commenter removed a comment and another added one.
	previous := prSnapshot{State: "OPEN", Head: "a", Items: map[string]activityValue{
		"comment:old": {UpdatedAt: "t1"}, "check:1": {Name: "CI", State: "COMPLETED", Conclusion: "SUCCESS"},
	}}
	current := prSnapshot{State: "OPEN", Head: "a", Items: map[string]activityValue{
		"comment:new": {UpdatedAt: "t2"}, "check:1": {Name: "CI", State: "COMPLETED", Conclusion: "FAILURE"},
	}}
	var r PRPoll
	r.compare(1, previous, current)
	if len(r.Changes) != 3 || r.Changes[0].Type != "check.updated" || r.Changes[0].After.Conclusion != "FAILURE" || r.Changes[1].Type != "comment.added" || r.Changes[1].ID != "new" || r.Changes[2].Type != "comment.removed" {
		t.Fatalf("unexpected changes: %+v", r.Changes)
	}
	r.Changes = nil
	r.compare(1, prSnapshot{State: "CLOSED"}, current)
	if len(r.Changes) != 1 || r.Changes[0].Type != "pr.reopened" {
		t.Fatalf("replayed old activity: %+v", r.Changes)
	}
}

func TestPRWatchFailedOutputPreservesCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.json")
	var buf bytes.Buffer
	if err := pollPRs(t.Context(), "acme/demo", path, &buf, activityFeed(t, activityFixture)); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	closed, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	edited := strings.Replace(activityFixture, "06:00:00", "06:01:00", 1)
	if err := pollPRs(t.Context(), "acme/demo", path, closed, activityFeed(t, edited)); err == nil {
		t.Fatal("expected output failure")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("acknowledged undelivered changes")
	}
}

func TestPRWatchCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.json")
	poll := func(pages ...string) PRPoll {
		t.Helper()
		var buf bytes.Buffer
		if err := pollPRs(t.Context(), "acme/demo", path, &buf, activityFeed(t, pages...)); err != nil {
			t.Fatal(err)
		}
		var report PRPoll
		if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	if r := poll(activityFixture); !r.Baseline || len(r.Changes) != 0 || r.Open != 1 {
		t.Fatal(r)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("unsafe checkpoint: %v %v", info, err)
	}
	before, _ := os.ReadFile(path)
	if bytes.Contains(before, []byte("Private title")) {
		t.Fatal("title stored")
	}
	for _, broken := range []string{
		`{"data":null}`,
		`{"errors":[{}],` + activityFixture[1:],
		strings.Replace(activityFixture, `"hasNextPage":false`, `"hasNextPage":true`, 1),
		strings.Replace(activityFixture, `"contexts"`, `"missing"`, 1),
		strings.Replace(activityFixture, `"statusCheckRollup"`, `"missing"`, 1),
		strings.Replace(activityFixture, `"id":"K"`, `"id":""`, 1),
		strings.Replace(activityFixture, "acme/demo", "other/repo", 1),
	} {
		var buf bytes.Buffer
		if err := pollPRs(t.Context(), "acme/demo", path, &buf, activityFeed(t, broken)); err == nil || buf.Len() != 0 {
			t.Fatalf("accepted partial result: %s", broken)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(before, after) {
			t.Fatal("failed poll advanced checkpoint")
		}
	}
	changed := strings.NewReplacer("06:00:00", "06:01:00", "APPROVED", "DISMISSED", "IN_PROGRESS", "COMPLETED", "PENDING", "SUCCESS", `"isResolved":false`, `"isResolved":true`, `"isDraft":false`, `"isDraft":true`).Replace(activityFixture)
	r := poll(changed)
	var kinds []string
	for _, e := range r.Changes {
		kinds = append(kinds, e.Type)
	}
	for _, want := range []string{"comment.updated", "review.updated", "inline.updated", "thread.updated", "check.updated", "status.updated", "draft.updated"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("missing %s: %v", want, kinds)
		}
	}
	if r := poll(changed); r.Baseline || len(r.Changes) != 0 {
		t.Fatal(r)
	}
	pushed := strings.ReplaceAll(changed, strings.Repeat("a", 40), strings.Repeat("b", 40))
	if r := poll(pushed); len(r.Changes) != 1 || r.Changes[0].Type != "head.updated" {
		t.Fatal(r)
	}
	empty := `{"data":{"repository":{"id":"R","nameWithOwner":"acme/demo","pullRequests":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}`
	node := strings.SplitN(pushed, `"nodes":[`, 2)[1]
	node = strings.TrimSuffix(node, `]}}}}`)
	merged := `{"data":{"repository":{"nameWithOwner":"acme/demo","pullRequest":` + strings.Replace(node, `"OPEN"`, `"MERGED"`, 1) + `}}}`
	if r := poll(empty, merged); r.Open != 0 || len(r.Changes) != 1 || r.Changes[0].Type != "pr.merged" {
		t.Fatal(r)
	}
	if r := poll(empty); len(r.Changes) != 0 {
		t.Fatal(r)
	}
	if r := poll(strings.Replace(activityFixture, `"number":3`, `"number":4`, 1)); len(r.Changes) == 0 || r.Changes[0].Type != "pr.opened" {
		t.Fatal(r)
	}
	if err := pollPRs(t.Context(), "other/demo", path, &bytes.Buffer{}, activityFeed(t)); err == nil {
		t.Fatal("accepted foreign checkpoint")
	}
	if err := pollPRs(t.Context(), "acme/demo", path, &bytes.Buffer{}, func(context.Context, ...string) ([]byte, error) { return nil, errors.New("offline") }); err == nil {
		t.Fatal("accepted transport failure")
	}
}
