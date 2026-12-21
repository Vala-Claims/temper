package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

const pullRequestQuery = `query($owner: String!, $name: String!, $endCursor: String) {
 repository(owner: $owner, name: $name) {
  nameWithOwner
  pullRequests(first: 100, after: $endCursor, states: OPEN, orderBy: {field: CREATED_AT, direction: ASC}) {
   nodes { number title isDraft headRefName headRefOid }
   pageInfo { hasNextPage endCursor }
  }
 }
}`

// ReadGitHub uses existing gh authentication and reads only open PR metadata.
func ReadGitHub(ctx context.Context, repo string) ([]ObservedPR, error) {
	return readGitHub(ctx, repo, func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "gh", args...).Output()
	})
}

func readGitHub(ctx context.Context, repo string, run func(context.Context, ...string) ([]byte, error)) ([]ObservedPR, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || !repoPattern.MatchString(repo) || name == "." || name == ".." {
		return nil, fmt.Errorf("invalid GitHub repository")
	}
	out, err := run(ctx, "api", "graphql", "--hostname", "github.com", "--paginate", "--slurp", "-f", "query="+pullRequestQuery, "-f", "owner="+owner, "-f", "name="+name)
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("gh read failed: %w: %s", err, strings.TrimSpace(string(e.Stderr)))
		}
		return nil, fmt.Errorf("gh read failed: %w", err)
	}
	var pages []struct {
		Errors []json.RawMessage
		Data   struct {
			Repository *struct {
				NameWithOwner string
				PullRequests  *struct {
					Nodes []struct {
						Number      int
						Title       string
						IsDraft     bool
						HeadRefName string
						HeadRefOID  string
					}
					PageInfo *struct {
						HasNextPage *bool
						EndCursor   string
					}
				}
			}
		}
	}
	if err := json.Unmarshal(out, &pages); err != nil {
		return nil, fmt.Errorf("decode GitHub pages: %w", err)
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("missing GitHub pages")
	}
	var result []ObservedPR
	for i, page := range pages {
		r := page.Data.Repository
		if len(page.Errors) != 0 || r == nil || !strings.EqualFold(r.NameWithOwner, repo) || r.PullRequests == nil {
			return nil, fmt.Errorf("invalid GitHub page %d", i+1)
		}
		info := r.PullRequests.PageInfo
		if info == nil || info.HasNextPage == nil || *info.HasNextPage != (i < len(pages)-1) || (*info.HasNextPage && info.EndCursor == "") || r.PullRequests.Nodes == nil {
			return nil, fmt.Errorf("incomplete GitHub pagination at page %d", i+1)
		}
		for _, p := range r.PullRequests.Nodes {
			state := "open"
			if p.IsDraft {
				state = "draft"
			}
			result = append(result, ObservedPR{PullRequest: PullRequest{Repo: strings.ToLower(repo), Number: p.Number, Title: p.Title, State: state}, Head: p.HeadRefOID, Branch: p.HeadRefName})
		}
	}
	return result, nil
}
