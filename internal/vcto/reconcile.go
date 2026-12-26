package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Enrollment is the explicit GitHub and Linear read scope.
type Enrollment struct{ repos, teams []string }

var teamPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var issueRef = regexp.MustCompile(`[A-Z][A-Z0-9]*-[0-9]+`)

// Enroll validates and canonicalizes the read scope. It grants no write authority.
func Enroll(repos, teams []string) (Enrollment, error) {
	if len(repos) == 0 || len(teams) == 0 {
		return Enrollment{}, fmt.Errorf("enroll at least one GitHub owner/repo and one Linear team ID")
	}
	e := Enrollment{}
	for _, repo := range repos {
		_, name, _ := strings.Cut(repo, "/")
		if !repoPattern.MatchString(repo) || name == "." || name == ".." {
			return Enrollment{}, fmt.Errorf("invalid GitHub repository %q", repo)
		}
		e.repos = append(e.repos, strings.ToLower(repo))
	}
	for _, team := range teams {
		if !teamPattern.MatchString(team) {
			return Enrollment{}, fmt.Errorf("invalid Linear team ID %q", team)
		}
		e.teams = append(e.teams, team)
	}
	slices.Sort(e.repos)
	e.repos = slices.Compact(e.repos)
	slices.Sort(e.teams)
	e.teams = slices.Compact(e.teams)
	return e, nil
}

func (e Enrollment) key() string {
	b, _ := json.Marshal([2][]string{e.repos, e.teams})
	return string(b)
}

// ObservedPR includes the branch and exact head involved in a read observation.
type ObservedPR struct {
	PullRequest
	Head   string `json:"head"`
	Branch string `json:"branch"`
}

// IssueAnchor is a Linear object the issue points at: a label, a tag, a
// project, an assignee, or a cycle. Name is what the dashboard shows; ID is
// the stable Linear UUID when the read included one.
type IssueAnchor struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// ObservedIssue is Linear's current issue projection, keyed by its stable ID.
type ObservedIssue struct {
	ID          string    `json:"id"`
	Identifier  string    `json:"identifier"`
	Team        string    `json:"team"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	UpdatedAt   time.Time `json:"updated_at"`
	CompletedAt time.Time `json:"completed_at"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
	// BlockedBy carries Linear's blocker references verbatim (identifier or
	// UUID); reconciliation resolves them against the observed team set.
	BlockedBy    []string      `json:"blocked_by,omitempty"`
	Priority     *int          `json:"priority,omitempty"`
	PriorityName string        `json:"priority_name,omitempty"`
	Assignee     *IssueAnchor  `json:"assignee,omitempty"`
	Project      *IssueAnchor  `json:"project,omitempty"`
	Cycle        *IssueAnchor  `json:"cycle,omitempty"`
	Labels       []IssueAnchor `json:"labels,omitempty"`
	Tags         []IssueAnchor `json:"tags,omitempty"`
}

// equalObservedIssue compares two observations field by field. It exists
// because BlockedBy is a slice, which makes the struct non-comparable with ==.
// Blocker references are compared as sets: observation order is not
// meaningful and must not register as a conflict.
func equalObservedIssue(a, b ObservedIssue) bool {
	if a.ID != b.ID || a.Identifier != b.Identifier || a.Team != b.Team || a.Title != b.Title ||
		a.State != b.State || !a.UpdatedAt.Equal(b.UpdatedAt) || !a.CompletedAt.Equal(b.CompletedAt) ||
		!a.CreatedAt.Equal(b.CreatedAt) || a.PriorityName != b.PriorityName || !sameOptionalInt(a.Priority, b.Priority) ||
		!sameAnchor(a.Assignee, b.Assignee) || !sameAnchor(a.Project, b.Project) || !sameAnchor(a.Cycle, b.Cycle) ||
		!sameAnchors(a.Labels, b.Labels) || !sameAnchors(a.Tags, b.Tags) {
		return false
	}
	if len(a.BlockedBy) != len(b.BlockedBy) {
		return false
	}
	set := make(map[string]bool, len(a.BlockedBy))
	for _, ref := range a.BlockedBy {
		set[ref] = true
	}
	for _, ref := range b.BlockedBy {
		if !set[ref] {
			return false
		}
	}
	return true
}

func sameOptionalInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameAnchor(a, b *IssueAnchor) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.ID == b.ID && a.Name == b.Name
}

func sameAnchors(a, b []IssueAnchor) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, ref := range a {
		seen[ref.ID+"\x00"+ref.Name]++
	}
	for _, ref := range b {
		key := ref.ID + "\x00" + ref.Name
		if seen[key] == 0 {
			return false
		}
		seen[key]--
	}
	return true
}

// Link is a candidate correlation from an unambiguous issue ID in a PR branch.
// It is informational and cannot authorize a workflow action.
type Link struct {
	IssueID    string `json:"issue_id"`
	Identifier string `json:"identifier"`
	Repo       string `json:"repo"`
	Number     int    `json:"number"`
	Head       string `json:"head"`
}

// ReconcileView includes the snapshot plus correlation and cache provenance.
// The fact field rides along unexported: the JSON contract of the snapshot
// file is unchanged, and the history append consumes it in-package.
type ReconcileView struct {
	Snapshot
	Cached           bool                `json:"cached"`
	Links            []Link              `json:"candidate_links"`
	ActiveRepo       string              `json:"active_repo,omitempty"`
	ActiveSource     string              `json:"active_source,omitempty"`
	EnrolledRepos    []string            `json:"enrolled_repos,omitempty"`
	EnrolledTeams    []string            `json:"enrolled_teams,omitempty"`
	Workers          []WorkerSummary     `json:"workers,omitempty"`
	ExternalSessions []ExternalSession   `json:"external_sessions,omitempty"`
	Operations       *OperationsMetrics  `json:"operations,omitempty"`
	Automation       *AutomationSnapshot `json:"automation,omitempty"`
	fact             SnapshotFact
}

// Fact returns the history fact this view projects — the counts and
// identifiers a ledger history row stores for this sync.
func (v ReconcileView) Fact() SnapshotFact { return v.fact }

type observation struct {
	Sources Sources         `json:"sources"`
	PRs     []ObservedPR    `json:"prs"`
	Issues  []ObservedIssue `json:"issues"`
}

// Reconcile makes one complete read; no subset is committed on failure.
func Reconcile(ctx context.Context, ledger *Ledger, scope Enrollment, now time.Time, github func(context.Context, string) ([]ObservedPR, error), linear func(context.Context, string) ([]ObservedIssue, error)) (ReconcileView, error) {
	if len(scope.repos) == 0 || len(scope.teams) == 0 {
		return ReconcileView{}, fmt.Errorf("missing enrollment")
	}
	o := observation{Sources: Sources{GitHubObservedAt: now.UTC(), LinearObservedAt: now.UTC()}}
	for _, repo := range scope.repos {
		rows, err := github(ctx, repo)
		if err != nil {
			return ReconcileView{}, fmt.Errorf("GitHub %s: %w", repo, err)
		}
		for _, row := range rows {
			if row.Repo != repo || row.Head == "" || row.Branch == "" {
				return ReconcileView{}, fmt.Errorf("invalid GitHub observation for %s", repo)
			}
			o.PRs = append(o.PRs, row)
		}
	}
	for _, team := range scope.teams {
		rows, err := linear(ctx, team)
		if err != nil {
			return ReconcileView{}, fmt.Errorf("Linear %s: %w", team, err)
		}
		for _, row := range rows {
			if row.Team != team {
				return ReconcileView{}, fmt.Errorf("Linear returned an issue outside team %s", team)
			}
			o.Issues = append(o.Issues, row)
		}
	}
	view, fact, err := o.view(now, false)
	if err != nil {
		return ReconcileView{}, err
	}
	view.fact = fact
	if err := ledger.save(ctx, scope, now, o); err != nil && !errors.Is(err, ErrScanSuperseded) {
		return ReconcileView{}, err
	}
	return view, nil
}

func (o observation) view(now time.Time, cached bool) (ReconcileView, SnapshotFact, error) {
	s := Snapshot{SchemaVersion: 1, GeneratedAt: now.UTC(), Sources: o.Sources, OpenPRs: []PullRequest{}, InReview: []Issue{}, InProgress: []Issue{}}
	type prKey struct {
		repo   string
		number int
	}
	prs := make([]PullRequest, 0, len(o.PRs))
	byPR := make(map[prKey]ObservedPR)
	for _, pr := range o.PRs {
		k := prKey{pr.Repo, pr.Number}
		if prior, ok := byPR[k]; ok && prior != pr {
			return ReconcileView{}, SnapshotFact{}, fmt.Errorf("conflicting GitHub observations for %s#%d", pr.Repo, pr.Number)
		}
		byPR[k] = pr
		prs = append(prs, pr.PullRequest)
	}
	issues := make(map[string]ObservedIssue)
	for _, row := range o.Issues {
		row.UpdatedAt = row.UpdatedAt.UTC()
		row.CompletedAt = row.CompletedAt.UTC()
		if row.ID == "" || row.Identifier == "" || row.UpdatedAt.IsZero() {
			return ReconcileView{}, SnapshotFact{}, fmt.Errorf("Linear issue is missing identity or updatedAt")
		}
		prior, ok := issues[row.ID]
		if ok && prior.UpdatedAt.Equal(row.UpdatedAt) && !equalObservedIssue(prior, row) {
			return ReconcileView{}, SnapshotFact{}, fmt.Errorf("conflicting Linear observations for %s", row.ID)
		}
		if !ok || row.UpdatedAt.After(prior.UpdatedAt) {
			issues[row.ID] = row
		}
	}
	projected := make([]Issue, 0, len(issues))
	ids := make(map[string]string)
	// Both the UUID and the human identifier resolve to the same canonical
	// identifier so blocker references display consistently.
	uuidToIdentifier := make(map[string]string, len(issues))
	for _, row := range issues {
		uuidToIdentifier[row.ID] = strings.ToUpper(row.Identifier)
	}
	for _, row := range issues {
		id := strings.ToUpper(row.Identifier)
		if other, ok := ids[id]; ok && other != row.ID {
			return ReconcileView{}, SnapshotFact{}, fmt.Errorf("ambiguous Linear identifier %s", id)
		}
		ids[id] = row.ID
		at := row.UpdatedAt
		if row.State == "done" {
			if row.CompletedAt.IsZero() {
				return ReconcileView{}, SnapshotFact{}, fmt.Errorf("completed Linear issue %s has no completedAt", id)
			}
			at = row.CompletedAt
		}
		blockers := resolveBlockers(row.BlockedBy, uuidToIdentifier, id)
		projected = append(projected, Issue{
			ID: row.ID, Title: row.Title, State: row.State, StateChangedAt: at, Blockers: blockers,
			Priority: row.Priority, PriorityName: row.PriorityName,
			Assignee: row.Assignee, Project: row.Project, Cycle: row.Cycle,
			Labels: row.Labels, Tags: row.Tags,
		})
	}
	if err := s.projectPRs(prs); err != nil {
		return ReconcileView{}, SnapshotFact{}, err
	}
	// An update may land during pagination; freshness remains the conservative
	// scan start, but the view may contain observations up to the render time.
	actualSources := s.Sources
	for _, issue := range projected {
		if issue.StateChangedAt.After(s.Sources.LinearObservedAt) {
			s.Sources.LinearObservedAt = issue.StateChangedAt
		}
	}
	if err := s.projectIssues(projected); err != nil {
		return ReconcileView{}, SnapshotFact{}, err
	}
	s.Sources = actualSources
	view := ReconcileView{Snapshot: s, Cached: cached, Links: []Link{}}
	for _, row := range s.OpenPRs {
		pr := byPR[prKey{row.Repo, row.Number}]
		if id := branchIssue(pr.Branch, ids); id != "" {
			view.Links = append(view.Links, Link{IssueID: ids[id], Identifier: id, Repo: row.Repo, Number: row.Number, Head: pr.Head})
		}
	}
	view.fact = factFromView(s, projected, issues)
	return view, view.fact, nil
}

// factFromView derives one history fact from what the view already projected,
// mirroring the live counts exactly so a history point and a live view
// compare without translation. Identifier slices are sorted: the underlying
// maps iterate in arbitrary order and the stored row must be deterministic.
func factFromView(s Snapshot, projected []Issue, latest map[string]ObservedIssue) SnapshotFact {
	slices.SortFunc(s.OpenPRs, func(a, b PullRequest) int { return strings.Compare(a.Repo, b.Repo) })
	fact := SnapshotFact{
		GeneratedAt:   s.GeneratedAt,
		OpenPRs:       len(s.OpenPRs),
		InReview:      len(s.InReview),
		InProgress:    len(s.InProgress),
		Completed24h:  s.CompletedLast24h,
		Cycle:         modalCycle(projected),
		OpenPRsByRepo: map[string]int{},
	}
	for _, pr := range s.OpenPRs {
		fact.OpenPRsByRepo[pr.Repo]++
	}
	cutoff24 := s.GeneratedAt.Add(-24 * time.Hour)
	for _, row := range projected {
		switch row.State {
		case "in_review":
			fact.ReviewIDs = append(fact.ReviewIDs, row.ID)
		case "in_progress":
			fact.ProgressIDs = append(fact.ProgressIDs, row.ID)
		case "done":
			if row.StateChangedAt.After(cutoff24) && !row.StateChangedAt.After(s.GeneratedAt) {
				fact.CompletedIDs = append(fact.CompletedIDs, row.ID)
			}
		}
		if row.State != "done" && row.State != "canceled" {
			fact.BacklogTotal++
			fact.BacklogIDs = append(fact.BacklogIDs, row.ID)
		}
	}
	// New-24h counts issue creation timestamps. Any observed issue without
	// one makes the count unknown — nil, never a quiet undercount.
	createdAtKnown := true
	var newIDs []string
	for _, row := range latest {
		at := row.CreatedAt.UTC()
		if at.IsZero() {
			createdAtKnown = false
			continue
		}
		if at.After(cutoff24) && !at.After(s.GeneratedAt) {
			newIDs = append(newIDs, row.ID)
		}
	}
	if createdAtKnown {
		n := len(newIDs)
		fact.New24h = &n
		fact.NewIDs = newIDs
	}
	sortStrings := func(xs *[]string) { slices.Sort(*xs); *xs = slices.Compact(*xs) }
	sortStrings(&fact.ReviewIDs)
	sortStrings(&fact.ProgressIDs)
	sortStrings(&fact.CompletedIDs)
	sortStrings(&fact.BacklogIDs)
	sortStrings(&fact.NewIDs)
	if len(fact.OpenPRsByRepo) == 0 {
		fact.OpenPRsByRepo = nil
	}
	return fact
}

// modalCycle picks the cycle most issues in the projection belong to, so one
// fact row names one cycle. Ties break on the name, which keeps the stored
// row deterministic regardless of map iteration order. Empty when no issue
// carried a cycle.
func modalCycle(projected []Issue) string {
	counts := map[string]int{}
	for _, row := range projected {
		if row.Cycle == nil {
			continue
		}
		name := strings.TrimSpace(row.Cycle.Name)
		if name == "" {
			name = strings.TrimSpace(row.Cycle.ID)
		}
		if name == "" {
			continue
		}
		counts[name]++
	}
	if len(counts) == 0 {
		return ""
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	slices.Sort(names)
	best := names[0]
	for _, name := range names[1:] {
		if counts[name] > counts[best] {
			best = name
		}
	}
	return best
}

func branchIssue(branch string, ids map[string]string) string {
	text := strings.ToUpper(branch)
	matched := ""
	for _, p := range issueRef.FindAllStringIndex(text, -1) {
		if p[0] > 0 && isRefChar(text[p[0]-1]) || p[1] < len(text) && isRefChar(text[p[1]]) {
			continue
		}
		id := text[p[0]:p[1]]
		if ids[id] == "" {
			continue
		}
		if matched != "" && matched != id {
			return ""
		}
		matched = id
	}
	return matched
}

func isRefChar(b byte) bool { return b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' }

// resolveBlockers canonicalizes blocker references for display: references
// that resolve to an observed issue become its uppercase identifier,
// anything else (a blocker outside the observed team set, or a raw UUID
// Linear returned without an identifier) is kept verbatim — the dashboard
// must show what Linear actually reported, never a guess. Self-references
// are dropped, duplicates are removed, and the result is sorted.
func resolveBlockers(refs []string, uuidToIdentifier map[string]string, selfID string) []string {
	if len(refs) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, ref := range refs {
		resolved := ref
		if identifier, ok := uuidToIdentifier[ref]; ok {
			resolved = identifier
		} else {
			resolved = strings.ToUpper(strings.TrimSpace(ref))
		}
		if resolved == "" || resolved == strings.ToUpper(selfID) || seen[resolved] {
			continue
		}
		seen[resolved] = true
		out = append(out, resolved)
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return out
}
