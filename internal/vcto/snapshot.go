// Package vcto projects software factory observations into an operator snapshot.
package vcto

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Sources records when each connector's view was observed, not when it was rendered.
type Sources struct {
	GitHubObservedAt time.Time `json:"github_observed_at"`
	LinearObservedAt time.Time `json:"linear_observed_at"`
}

// PullRequest identifies a GitHub PR within its repository.
type PullRequest struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
}

// Issue records a Linear issue at a workflow transition, keyed by its stable ID.
type Issue struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	State          string    `json:"state"`
	StateChangedAt time.Time `json:"state_changed_at"`
	// Blockers lists the identifiers of issues blocking this one, sorted and
	// deduplicated. Empty means no known blockers — it never invents one.
	Blockers []string `json:"blockers,omitempty"`
	// Priority, assignee, project, cycle, labels, and tags are copied from
	// the Linear read. Empty means the sync did not observe them.
	Priority     *int          `json:"priority,omitempty"`
	PriorityName string        `json:"priority_name,omitempty"`
	Assignee     *IssueAnchor  `json:"assignee,omitempty"`
	Project      *IssueAnchor  `json:"project,omitempty"`
	Cycle        *IssueAnchor  `json:"cycle,omitempty"`
	Labels       []IssueAnchor `json:"labels,omitempty"`
	Tags         []IssueAnchor `json:"tags,omitempty"`
}

// Snapshot is the versioned read model for the VCTO dashboard.
type Snapshot struct {
	SchemaVersion    int           `json:"schema_version"`
	GeneratedAt      time.Time     `json:"generated_at"`
	Sources          Sources       `json:"sources"`
	OpenPRs          []PullRequest `json:"open_prs"`
	InReview         []Issue       `json:"in_review"`
	InProgress       []Issue       `json:"in_progress"`
	CompletedLast24h int           `json:"completed_last_24h"`
}

type fixture struct {
	Sources      Sources       `json:"sources"`
	PullRequests []PullRequest `json:"pull_requests"`
	Issues       []Issue       `json:"issues"`
}

var repoPattern = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)

// ReadSnapshot reads one local JSON fixture and projects its observations at now.
func ReadSnapshot(r io.Reader, now time.Time) (Snapshot, error) {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var f fixture
	if err := d.Decode(&f); err != nil {
		return Snapshot{}, fmt.Errorf("decode fixture: %w", err)
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			return Snapshot{}, fmt.Errorf("fixture must contain exactly one JSON value")
		}
		return Snapshot{}, fmt.Errorf("decode fixture trailing data: %w", err)
	}
	if f.PullRequests == nil || f.Issues == nil {
		return Snapshot{}, fmt.Errorf("fixture requires pull_requests and issues arrays")
	}
	githubAt, linearAt := f.Sources.GitHubObservedAt, f.Sources.LinearObservedAt
	if githubAt.IsZero() || linearAt.IsZero() || githubAt.After(now) || linearAt.After(now) {
		return Snapshot{}, fmt.Errorf("fixture requires GitHub and Linear observation times at or before the snapshot time")
	}

	s := Snapshot{
		SchemaVersion: 1,
		GeneratedAt:   now.UTC(),
		Sources:       Sources{GitHubObservedAt: githubAt.UTC(), LinearObservedAt: linearAt.UTC()},
		OpenPRs:       []PullRequest{},
		InReview:      []Issue{},
		InProgress:    []Issue{},
	}
	if err := s.projectPRs(f.PullRequests); err != nil {
		return Snapshot{}, err
	}
	if err := s.projectIssues(f.Issues); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

func (s *Snapshot) projectPRs(prs []PullRequest) error {
	type key struct {
		repo   string
		number int
	}
	seen := make(map[key]PullRequest, len(prs))
	for i, pr := range prs {
		_, name, _ := strings.Cut(pr.Repo, "/")
		if !repoPattern.MatchString(pr.Repo) || name == "." || name == ".." || pr.Number < 1 || strings.TrimSpace(pr.Title) == "" {
			return fmt.Errorf("pull_requests[%d]: requires an OWNER/REPO, positive number, and title", i)
		}
		switch pr.State {
		case "open", "draft", "closed", "merged":
		default:
			return fmt.Errorf("pull_requests[%d]: invalid state %q", i, pr.State)
		}
		pr.Repo = strings.ToLower(pr.Repo) // GitHub repo identity is case-insensitive.
		k := key{pr.Repo, pr.Number}
		if prior, exists := seen[k]; exists {
			if prior != pr {
				return fmt.Errorf("conflicting observations for %s#%d", pr.Repo, pr.Number)
			}
			continue
		}
		seen[k] = pr
		if pr.State == "open" || pr.State == "draft" {
			s.OpenPRs = append(s.OpenPRs, pr)
		}
	}
	slices.SortFunc(s.OpenPRs, func(a, b PullRequest) int {
		if byRepo := strings.Compare(a.Repo, b.Repo); byRepo != 0 {
			return byRepo
		}
		return a.Number - b.Number
	})
	return nil
}

func (s *Snapshot) projectIssues(issues []Issue) error {
	type revision struct {
		id string
		at time.Time
	}
	seen := make(map[revision]Issue, len(issues))
	latest := make(map[string]Issue, len(issues))
	for i, issue := range issues {
		if issue.ID == "" || issue.ID != strings.TrimSpace(issue.ID) || strings.TrimSpace(issue.Title) == "" {
			return fmt.Errorf("issues[%d]: requires a stable ID and title", i)
		}
		if issue.StateChangedAt.IsZero() || issue.StateChangedAt.After(s.Sources.LinearObservedAt) {
			return fmt.Errorf("issues[%d]: state_changed_at must be at or before the Linear observation time", i)
		}
		switch issue.State {
		case "triage", "backlog", "todo", "in_progress", "in_review", "done", "canceled", "other":
		default:
			return fmt.Errorf("issues[%d]: invalid state %q", i, issue.State)
		}
		issue.StateChangedAt = issue.StateChangedAt.UTC()
		for j, ref := range issue.Blockers {
			if strings.TrimSpace(ref) == "" {
				return fmt.Errorf("issues[%d]: blockers[%d] must not be empty", i, j)
			}
		}
		k := revision{issue.ID, issue.StateChangedAt}
		if prior, exists := seen[k]; exists && !equalIssue(prior, issue) {
			return fmt.Errorf("conflicting observations for issue %q at %s", issue.ID, issue.StateChangedAt.Format(time.RFC3339Nano))
		}
		seen[k] = issue
		if prior, exists := latest[issue.ID]; !exists || issue.StateChangedAt.After(prior.StateChangedAt) {
			latest[issue.ID] = issue
		}
	}

	cutoff := s.GeneratedAt.Add(-24 * time.Hour)
	for _, issue := range latest {
		switch issue.State {
		case "in_review":
			s.InReview = append(s.InReview, issue)
		case "in_progress":
			s.InProgress = append(s.InProgress, issue)
		case "done":
			if issue.StateChangedAt.After(cutoff) && !issue.StateChangedAt.After(s.GeneratedAt) {
				s.CompletedLast24h++
			}
		}
	}
	byID := func(a, b Issue) int { return strings.Compare(a.ID, b.ID) }
	slices.SortFunc(s.InReview, byID)
	slices.SortFunc(s.InProgress, byID)
	return nil
}

// equalIssue compares two snapshot issues field by field. It exists because
// Blockers is a slice, which makes the struct non-comparable with ==.
// Blocker references are compared as sets: order is not meaningful and must
// not register as a conflicting observation.
func equalIssue(a, b Issue) bool {
	if a.ID != b.ID || a.Title != b.Title || a.State != b.State || !a.StateChangedAt.Equal(b.StateChangedAt) ||
		a.PriorityName != b.PriorityName || !sameOptionalInt(a.Priority, b.Priority) ||
		!sameAnchor(a.Assignee, b.Assignee) || !sameAnchor(a.Project, b.Project) || !sameAnchor(a.Cycle, b.Cycle) ||
		!sameAnchors(a.Labels, b.Labels) || !sameAnchors(a.Tags, b.Tags) {
		return false
	}
	if len(a.Blockers) != len(b.Blockers) {
		return false
	}
	set := make(map[string]bool, len(a.Blockers))
	for _, ref := range a.Blockers {
		set[ref] = true
	}
	for _, ref := range b.Blockers {
		if !set[ref] {
			return false
		}
	}
	return true
}
