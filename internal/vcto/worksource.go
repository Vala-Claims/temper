package vcto

import (
	"context"
	"io"
)

// PRSource reads open pull-request observations for one repository.
// ReadGitHub is the production implementation.
type PRSource interface {
	ReadPRs(ctx context.Context, repo string) ([]ObservedPR, error)
}

// IssueSource reads issue observations for one team over a session that the
// caller releases with Close.
type IssueSource interface {
	ListIssues(ctx context.Context, team string) ([]ObservedIssue, error)
	Close() error
}

// GitHubPR adapts ReadGitHub to PRSource. It is stateless: gh
// authentication comes from the environment, as in every other path.
type GitHubPR struct{}

// ReadPRs implements PRSource.
func (GitHubPR) ReadPRs(ctx context.Context, repo string) ([]ObservedPR, error) {
	return ReadGitHub(ctx, repo)
}

// LinearIssues adapts the shared MCP session from OpenLinearMCPReader to
// IssueSource. One session serves every enrolled team, as in the sync path.
type LinearIssues struct {
	read   func(context.Context, string) ([]ObservedIssue, error)
	closer func() error
}

// OpenLinearIssues performs the OAuth-backed handshake once and returns a
// source whose ListIssues reuses the same session.
func OpenLinearIssues(ctx context.Context, profile string, stderr io.Writer) (*LinearIssues, error) {
	read, closer, err := OpenLinearMCPReader(ctx, profile, stderr)
	if err != nil {
		return nil, err
	}
	return &LinearIssues{read: read, closer: closer}, nil
}

// ListIssues implements IssueSource.
func (s *LinearIssues) ListIssues(ctx context.Context, team string) ([]ObservedIssue, error) {
	return s.read(ctx, team)
}

// Close implements IssueSource.
func (s *LinearIssues) Close() error {
	if s.closer == nil {
		return nil
	}
	return s.closer()
}
