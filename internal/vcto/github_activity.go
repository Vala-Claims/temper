package vcto

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// This is a separate projection from ReadGitHub: the full Linear reconciliation
// needs only PR metadata and should not pay the cost of every review thread.
const (
	activityInfo   = `pageInfo { hasNextPage endCursor }`
	commentFields  = `id updatedAt`
	reviewFields   = `id state updatedAt`
	threadFields   = `id isResolved comments(first:20) { nodes { ` + commentFields + ` } ` + activityInfo + ` }`
	contextFields  = `__typename ... on CheckRun { id name status conclusion } ... on StatusContext { id context state }`
	activityFields = `id number title headRefOid baseRefName state isDraft reviewDecision mergeStateStatus
 comments(first:30) { nodes { ` + commentFields + ` } ` + activityInfo + ` }
 reviews(first:30) { nodes { ` + reviewFields + ` } ` + activityInfo + ` }
 reviewThreads(first:30) { nodes { ` + threadFields + ` } ` + activityInfo + ` }
 commits(last:1) { nodes { commit { oid statusCheckRollup { id state contexts(first:50) { nodes { ` + contextFields + ` } ` + activityInfo + ` } } } } }`
	openFilter    = `states:OPEN,orderBy:{field:CREATED_AT,direction:ASC}`
	activityQuery = `query($owner:String!,$name:String!){repository(owner:$owner,name:$name){id nameWithOwner pullRequests(first:20,` + openFilter + `){ nodes { ` + activityFields + ` } ` + activityInfo + ` }}}`
	finalQuery    = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){nameWithOwner pullRequest(number:$number){ ` + activityFields + ` }}}`
)

type activityRun func(context.Context, ...string) ([]byte, error)
type activityClient struct {
	ctx context.Context
	run activityRun
}

func (c activityClient) query(query string, out any, vars ...string) error {
	args := []string{"api", "graphql", "--hostname", "github.com", "-f", "query=" + query}
	data, err := c.run(c.ctx, append(args, vars...)...)
	if err != nil {
		return fmt.Errorf("gh activity query: %w", err)
	}
	envelope := struct {
		Data   any
		Errors []json.RawMessage
	}{Data: out}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("decode GitHub activity: %w", err)
	}
	if len(envelope.Errors) > 0 || envelope.Data == nil {
		return fmt.Errorf("GitHub returned incomplete activity (%d errors)", len(envelope.Errors))
	}
	return nil
}

type activityPage[T any] struct {
	Nodes    []T
	PageInfo struct {
		HasNextPage *bool
		EndCursor   string
	}
}

// Follow each connection's cursor separately. gh --paginate cannot advance
// independent comment, thread and check cursors in a single repository query.
func (p activityPage[T]) all(c activityClient, kind, id, field, fields string) ([]T, error) {
	var nodes []T
	seen := map[string]bool{}
	for {
		if id == "" || p.Nodes == nil || p.PageInfo.HasNextPage == nil {
			return nil, fmt.Errorf("incomplete %s.%s page", kind, field)
		}
		nodes = append(nodes, p.Nodes...)
		if !*p.PageInfo.HasNextPage {
			return nodes, nil
		}
		cursor := p.PageInfo.EndCursor
		if cursor == "" || seen[cursor] || len(p.Nodes) == 0 {
			return nil, fmt.Errorf("invalid %s.%s cursor", kind, field)
		}
		seen[cursor] = true
		options := "first:100"
		if kind == "Repository" {
			options = "first:20," + openFilter
		}
		query := fmt.Sprintf(`query($id:ID!,$cursor:String!){node(id:$id){id ... on %s {page:%s(%s,after:$cursor){nodes{%s} %s}}}}`, kind, field, options, fields, activityInfo)
		var next struct {
			Node struct {
				ID   string
				Page activityPage[T]
			}
		}
		if err := c.query(query, &next, "-f", "id="+id, "-f", "cursor="+cursor); err != nil {
			return nil, err
		}
		if next.Node.ID != id {
			return nil, fmt.Errorf("mismatched GitHub %s page", kind)
		}
		p = next.Node.Page
	}
}

type activityComment struct{ ID, UpdatedAt, State string }
type activityThread struct {
	ID         string
	IsResolved *bool
	Comments   activityPage[activityComment]
}
type activityContext struct {
	Kind                                         string `json:"__typename"`
	ID, Name, Status, Conclusion, Context, State string
}
type activityPR struct {
	ID, Title, HeadRefOID, BaseRefName, State, ReviewDecision, MergeStateStatus string
	Number                                                                      int
	IsDraft                                                                     *bool
	Comments, Reviews                                                           activityPage[activityComment]
	ReviewThreads                                                               activityPage[activityThread]
	Commits                                                                     struct {
		Nodes []struct {
			Commit struct {
				OID               string
				StatusCheckRollup json.RawMessage
			}
		}
	}
}

func readActivity(ctx context.Context, repo string, previous map[int]prSnapshot, run activityRun) (map[int]prSnapshot, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || !repoPattern.MatchString(repo) || name == "." || name == ".." {
		return nil, fmt.Errorf("invalid GitHub repository")
	}
	c := activityClient{ctx, run}
	vars := []string{"-f", "owner=" + owner, "-f", "name=" + name}
	var result struct {
		Repository struct {
			ID, NameWithOwner string
			PullRequests      activityPage[activityPR]
		}
	}
	if err := c.query(activityQuery, &result, vars...); err != nil {
		return nil, err
	}
	r := result.Repository
	if !strings.EqualFold(r.NameWithOwner, repo) {
		return nil, fmt.Errorf("unexpected GitHub repository")
	}
	prs, err := r.PullRequests.all(c, "Repository", r.ID, "pullRequests", activityFields)
	if err != nil {
		return nil, err
	}
	current := make(map[int]prSnapshot)
	for _, pr := range prs {
		if _, dup := current[pr.Number]; dup || pr.State != "OPEN" {
			return nil, fmt.Errorf("inconsistent open PR #%d", pr.Number)
		}
		snap, err := pr.snapshot(c)
		if err != nil {
			return nil, fmt.Errorf("PR #%d: %w", pr.Number, err)
		}
		current[pr.Number] = snap
	}
	// Absence alone is not evidence of a merge or close. Confirm the state and
	// collect final activity, then retain only a marker to recognize reopens.
	for _, n := range slices.Sorted(maps.Keys(previous)) {
		if _, ok := current[n]; ok {
			continue
		}
		if previous[n].State != "OPEN" {
			current[n] = previous[n]
			continue
		}
		var last struct {
			Repository struct {
				NameWithOwner string
				PullRequest   activityPR
			}
		}
		if err := c.query(finalQuery, &last, append(vars, "-F", "number="+strconv.Itoa(n))...); err != nil {
			return nil, err
		}
		pr := last.Repository.PullRequest
		if !strings.EqualFold(last.Repository.NameWithOwner, repo) || pr.Number != n || (pr.State != "MERGED" && pr.State != "CLOSED") {
			return nil, fmt.Errorf("unconfirmed disappearance of PR #%d", n)
		}
		snap, err := pr.snapshot(c)
		if err != nil {
			return nil, fmt.Errorf("PR #%d: %w", n, err)
		}
		current[n] = snap
	}
	return current, nil
}

func (p activityPR) snapshot(c activityClient) (prSnapshot, error) {
	var s prSnapshot
	if p.Number < 1 || p.ID == "" || p.Title == "" || p.BaseRefName == "" || p.IsDraft == nil || p.MergeStateStatus == "" || !gitHubHead.MatchString(p.HeadRefOID) || len(p.Commits.Nodes) != 1 || p.Commits.Nodes[0].Commit.OID != p.HeadRefOID {
		return s, fmt.Errorf("incomplete or inconsistent PR metadata")
	}
	s = prSnapshot{State: p.State, Head: p.HeadRefOID, Items: map[string]activityValue{
		"title": {State: fmt.Sprintf("%x", sha256.Sum256([]byte(p.Title)))}, "base": {State: p.BaseRefName}, "draft": {State: strconv.FormatBool(*p.IsDraft)}, "decision": {State: p.ReviewDecision}, "mergeability": {State: p.MergeStateStatus},
	}}
	add := func(kind, id string, v activityValue) error {
		key := kind + ":" + id
		if _, exists := s.Items[key]; exists || id == "" {
			return fmt.Errorf("invalid or duplicate %s", kind)
		}
		s.Items[key] = v
		return nil
	}
	comments := func(page activityPage[activityComment], parent, id, kind string) error {
		field, fields := "comments", commentFields
		if kind == "review" {
			field, fields = "reviews", reviewFields
		}
		rows, err := page.all(c, parent, id, field, fields)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.UpdatedAt == "" || (kind == "review" && row.State == "") {
				return fmt.Errorf("incomplete %s", kind)
			}
			if err := add(kind, row.ID, activityValue{UpdatedAt: row.UpdatedAt, State: row.State}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := comments(p.Comments, "PullRequest", p.ID, "comment"); err != nil {
		return s, err
	}
	if err := comments(p.Reviews, "PullRequest", p.ID, "review"); err != nil {
		return s, err
	}
	threads, err := p.ReviewThreads.all(c, "PullRequest", p.ID, "reviewThreads", threadFields)
	if err != nil {
		return s, err
	}
	for _, t := range threads {
		if t.IsResolved == nil {
			return s, fmt.Errorf("missing resolution state")
		}
		if err := add("thread", t.ID, activityValue{State: strconv.FormatBool(*t.IsResolved)}); err != nil {
			return s, err
		}
		if err := comments(t.Comments, "PullRequestReviewThread", t.ID, "inline"); err != nil {
			return s, err
		}
	}
	raw := p.Commits.Nodes[0].Commit.StatusCheckRollup
	if string(raw) == "null" {
		return s, nil
	} // no statuses yet, distinct from missing data
	var rollup struct {
		ID, State string
		Contexts  activityPage[activityContext]
	}
	if err := json.Unmarshal(raw, &rollup); err != nil || rollup.State == "" {
		return s, fmt.Errorf("invalid status rollup")
	}
	s.Items["rollup"] = activityValue{State: rollup.State}
	contexts, err := rollup.Contexts.all(c, "StatusCheckRollup", rollup.ID, "contexts", contextFields)
	if err != nil {
		return s, err
	}
	for _, row := range contexts {
		var kind string
		var value activityValue
		switch row.Kind {
		case "CheckRun":
			kind = "check"
			value = activityValue{Name: row.Name, State: row.Status, Conclusion: row.Conclusion}
		case "StatusContext":
			kind = "status"
			value = activityValue{Name: row.Context, State: row.State}
		}
		if value.Name == "" || value.State == "" {
			return s, fmt.Errorf("invalid check or commit status")
		}
		if err := add(kind, row.ID, value); err != nil {
			return s, err
		}
	}
	return s, nil
}
