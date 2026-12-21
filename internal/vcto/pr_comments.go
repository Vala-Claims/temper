package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	prCommentsFileName      = "pr-comments.json"
	maxClassifyComments     = 50
	maxCommentBodyBytes     = 8192
	maxClassifyPayloadBytes = 128 * 1024
)

var commentNodeIDPattern = regexp.MustCompile(`^[A-Za-z0-9_+/=-]+$`)

// prComment is the bounded, author-free representation written only inside
// the isolated worktree for a classify job.
type prComment struct {
	NodeID    string `json:"node_id"`
	Kind      string `json:"kind"`
	Body      string `json:"body"`
	Path      string `json:"path,omitempty"`
	Line      int    `json:"line,omitempty"`
	URL       string `json:"url,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type prCommentsFile struct {
	SchemaVersion int         `json:"schema_version"`
	Repo          string      `json:"repo"`
	PR            int         `json:"pr"`
	Head          string      `json:"head"`
	Comments      []prComment `json:"comments"`
}

func fetchPRComments(ctx context.Context, repo string, j PRJob) ([]prComment, error) {
	if j.Action != "classify" && j.Action != "remediate" {
		return nil, fmt.Errorf("comment fetch requires a classify job")
	}
	type ref struct{ kind, id string }
	var refs []ref
	seen := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(j.Sources)) {
		kind, id, ok := strings.Cut(key, ":")
		if !ok || (j.Action == "classify" && kind != "comment" && kind != "inline") || (j.Action == "remediate" && kind != "review") {
			return nil, fmt.Errorf("classify job has an unsupported source key")
		}
		if !commentNodeIDPattern.MatchString(id) {
			return nil, fmt.Errorf("classify job has an invalid comment node ID")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		refs = append(refs, ref{kind: kind, id: id})
	}
	if len(refs) == 0 {
		return nil, fmt.Errorf("classify job has no comment sources")
	}
	if len(refs) > maxClassifyComments {
		return nil, fmt.Errorf("classify job exceeds %d comments", maxClassifyComments)
	}
	quoted := make([]string, 0, len(refs))
	for _, r := range refs {
		quoted = append(quoted, `"`+r.id+`"`)
	}
	query := `query { nodes(ids: [` + strings.Join(quoted, ",") + `]) { __typename ... on IssueComment { id body updatedAt url } ... on PullRequestReviewComment { id body updatedAt path line url } } }`
	if j.Action == "remediate" {
		query = `query { nodes(ids: [` + strings.Join(quoted, ",") + `]) { __typename ... on PullRequestReview { id body updatedAt url state } } }`
	}
	out, err := exec.CommandContext(ctx, "gh", "api", "graphql", "--hostname", "github.com", "-f", "query="+query).Output()
	if err != nil {
		return nil, fmt.Errorf("gh comment read failed")
	}
	var page struct {
		Errors []json.RawMessage
		Data   struct {
			Nodes []*struct {
				Typename  string `json:"__typename"`
				State     string
				ID        string
				Body      string
				UpdatedAt string
				URL       string
				Path      string
				Line      *int
			}
		}
	}
	if json.Unmarshal(out, &page) != nil || len(page.Errors) != 0 || len(page.Data.Nodes) != len(refs) {
		return nil, fmt.Errorf("invalid GitHub comment response")
	}
	byID := make(map[string]*struct {
		Typename  string `json:"__typename"`
		State     string
		ID        string
		Body      string
		UpdatedAt string
		URL       string
		Path      string
		Line      *int
	}, len(page.Data.Nodes))
	for _, n := range page.Data.Nodes {
		if n == nil || n.ID == "" || !commentNodeIDPattern.MatchString(n.ID) {
			return nil, fmt.Errorf("missing GitHub comment")
		}
		if _, ok := byID[n.ID]; ok {
			return nil, fmt.Errorf("duplicate GitHub comment")
		}
		byID[n.ID] = n
	}
	result := make([]prComment, 0, len(refs))
	total := 0
	for _, r := range refs {
		n := byID[r.id]
		if n == nil {
			return nil, fmt.Errorf("GitHub comment %s unavailable", r.id)
		}
		expectedType := "IssueComment"
		if r.kind == "inline" {
			expectedType = "PullRequestReviewComment"
		}
		if r.kind == "review" {
			expectedType = "PullRequestReview"
			if n.State != "CHANGES_REQUESTED" || n.UpdatedAt != j.Sources["review:"+r.id].UpdatedAt {
				return nil, fmt.Errorf("change request no longer current")
			}
		}
		if n.Typename != expectedType {
			return nil, fmt.Errorf("GitHub comment %s has unexpected type", r.id)
		}
		body := limitCommentBody(n.Body)
		total += len(body)
		if total > maxClassifyPayloadBytes {
			return nil, fmt.Errorf("classify payload exceeds %d bytes", maxClassifyPayloadBytes)
		}
		c := prComment{NodeID: n.ID, Kind: r.kind, Body: body, UpdatedAt: n.UpdatedAt, URL: n.URL}
		if r.kind == "inline" {
			c.Path = n.Path
			if n.Line != nil {
				c.Line = *n.Line
			}
		}
		result = append(result, c)
	}
	return result, nil
}

func limitCommentBody(s string) string {
	if len(s) <= maxCommentBodyBytes {
		return s
	}
	b := []byte(s)[:maxCommentBodyBytes]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b) + "\n[comment truncated]"
}

func writePRComments(root, repo string, pr int, head string, comments []prComment) error {
	if strings.TrimSpace(root) == "" || len(comments) == 0 {
		return fmt.Errorf("worktree and comments are required")
	}
	path := filepath.Join(root, prCommentsFileName)
	data, err := json.MarshalIndent(prCommentsFile{
		SchemaVersion: 1, Repo: repo, PR: pr, Head: head, Comments: comments,
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
