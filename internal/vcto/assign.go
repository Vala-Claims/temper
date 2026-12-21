package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Vala-Claims/temper/internal/config"
)

// AssignPreview reports what dispatching one triaged Linear issue would do,
// without reading the worker inventory or touching dispatch state. The
// Decider block, when present, is advisory display-only output.
type AssignPreview struct {
	Issue             string                 `json:"issue"`
	IssueUUID         string                 `json:"issue_uuid,omitempty"`
	Repository        string                 `json:"repository"`
	Owner             string                 `json:"owner"`
	Title             string                 `json:"title"`
	Goal              string                 `json:"goal"`
	ExpectedUpdatedAt time.Time              `json:"expected_updated_at"`
	Blockers          []string               `json:"blockers"`
	Decider           *TriageDeciderAdvisory `json:"decider,omitempty"`
}

// AssignResult pairs the preview with the dispatched run (apply mode only).
type AssignResult struct {
	Preview AssignPreview `json:"preview"`
	Launch  *LaunchResult `json:"launch,omitempty"`
}

// AssignOptions bounds one assign call.
type AssignOptions struct {
	Profile           string
	Issue             string
	Team              string
	Repo              string
	Owner             string
	WorkersFixture    string
	QuotaProfile      string
	LedgerPath        string
	CheckoutRoot      string
	Job               string
	Worker            string
	Model             string
	CursorAddOnOK     bool
	Apply             bool
	ExpectedUpdatedAt time.Time
	Advisor           *TriageAdvisor
}

// AssignIssue previews or launches a build for one triaged Linear issue.
func AssignIssue(ctx context.Context, cfg config.Config, opts AssignOptions, stderr io.Writer) (AssignResult, error) {
	s, err := openTriageSession(ctx, opts.Profile, opts.Issue, opts.Team, opts.Repo, opts.Owner, stderr)
	if err != nil {
		return AssignResult{}, err
	}
	defer s.Close()
	preview, err := previewAssign(ctx, s, opts, time.Now())
	if err != nil {
		return AssignResult{}, err
	}
	result := AssignResult{Preview: preview}
	if !opts.Apply {
		return result, nil
	}
	if len(preview.Blockers) > 0 {
		return result, fmt.Errorf("issue is not ready to assign: %s", strings.Join(preview.Blockers, "; "))
	}
	if !opts.ExpectedUpdatedAt.Equal(preview.ExpectedUpdatedAt) {
		return result, fmt.Errorf("--expected-updated-at must match the preview revision %s", preview.ExpectedUpdatedAt.Format(time.RFC3339Nano))
	}
	launch, err := runAssignedDispatch(ctx, cfg, opts, preview.Goal)
	if launch.Decision.State != "" || launch.RunID != "" {
		result.Launch = &launch
	}
	if err != nil {
		return result, err
	}
	// A dispatched run is now confirmed: move Todo -> In Progress so the
	// chain can reach handoff (which requires statusType=started).
	if launch.RunID == "" {
		return result, noRunIDLaunchError(launch)
	}
	ledger, ledgerErr := OpenLedger(ctx, opts.LedgerPath)
	if ledgerErr != nil {
		return result, fmt.Errorf("run %s dispatched but the ledger could not be opened to record In Progress: %w", launch.RunID, ledgerErr)
	}
	defer ledger.Close()
	if err := markInProgress(ctx, ledger, s, opts.Issue, opts.Team, opts.Repo, opts.Owner, preview.ExpectedUpdatedAt, stderr); err != nil {
		return result, fmt.Errorf("run %s dispatched but the In Progress transition failed: %w", launch.RunID, err)
	}
	return result, nil
}

type assignedIssue struct {
	ID, UUID, TeamID, Title, Description, StatusType, AssigneeID string
	UpdatedAt, ArchivedAt                                        time.Time
}

func previewAssign(ctx context.Context, caller linearToolCaller, opts AssignOptions, now time.Time) (AssignPreview, error) {
	p := AssignPreview{Issue: opts.Issue, Repository: opts.Repo, Owner: opts.Owner, Blockers: []string{}}
	if !issueRef.MatchString(opts.Issue) || issueRef.FindString(opts.Issue) != opts.Issue {
		return p, fmt.Errorf("use an exact Linear issue identifier such as VAL-123")
	}
	for _, id := range []string{opts.Team, opts.Owner} {
		u, e := uuid.Parse(id)
		if e != nil || u.String() != id {
			return p, fmt.Errorf("team and owner must be canonical Linear UUIDs")
		}
	}
	if _, err := Enroll([]string{opts.Repo}, []string{opts.Team}); err != nil {
		return p, err
	}
	if !teamPattern.MatchString(opts.Worker) || strings.TrimSpace(opts.Model) == "" {
		return p, fmt.Errorf("worker identifier and model are required")
	}
	if strings.TrimSpace(opts.Job) == "" {
		return p, fmt.Errorf("stable job identifier is required")
	}
	_ = now
	var row assignedIssue
	if err := callAssignTool(ctx, caller, "get_issue", map[string]any{"id": opts.Issue, "fields": []string{"id", "uuid", "teamId", "title", "description", "statusType", "assigneeId", "updatedAt", "archivedAt"}}, &row); err != nil {
		return p, err
	}
	if row.ID != opts.Issue || row.TeamID != opts.Team {
		return p, fmt.Errorf("Linear issue does not match the requested identifier and enrolled team")
	}
	p.IssueUUID = row.UUID
	p.ExpectedUpdatedAt = row.UpdatedAt
	p.Title = strings.TrimSpace(row.Title)
	p.Goal = buildAssignGoal(row.Title, row.Description)
	// Advisory display-only, preview mode only: the apply path must stay
	// byte-identical to today's shape, and the decider never feeds --apply.
	if opts.Advisor != nil && !opts.Apply {
		if adv, advErr := triageAskAdvisory(ctx, opts.Advisor, row.Title, row.Description); advErr == nil && adv != nil {
			p.Decider = adv
		}
	}
	if row.StatusType != "unstarted" || !row.ArchivedAt.IsZero() {
		p.Blockers = append(p.Blockers, "issue is not in an unstarted (Todo) status")
	}
	if row.AssigneeID == "" {
		p.Blockers = append(p.Blockers, "issue is unassigned")
	} else if row.AssigneeID != opts.Owner {
		p.Blockers = append(p.Blockers, "assignee differs from configured owner")
	}
	if row.UpdatedAt.IsZero() {
		p.Blockers = append(p.Blockers, "missing issue revision timestamp")
	}
	if p.Title == "" {
		p.Blockers = append(p.Blockers, "issue has no title")
	}
	if strings.TrimSpace(row.Description) == "" {
		p.Blockers = append(p.Blockers, "issue has no description")
	}
	return p, nil
}

func buildAssignGoal(title, description string) string {
	title = strings.TrimSpace(title)
	description = strings.TrimSpace(description)
	switch {
	case title == "" && description == "":
		return ""
	case description == "":
		return title
	case title == "":
		return description
	default:
		return title + "\n\n" + description
	}
}

func callAssignTool(ctx context.Context, caller linearToolCaller, name string, args map[string]any, dest any) error {
	// Read-only tools only, mirroring the triage preview's allowlist.
	// save_issue is issued directly by the apply paths, never through this.
	switch name {
	case "get_issue", "list_issue_statuses":
	default:
		return fmt.Errorf("tool %q is not permitted in assign", name)
	}
	r, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return fmt.Errorf("Linear MCP %s: %w", name, err)
	}
	if r == nil || r.IsError {
		return fmt.Errorf("Linear MCP %s rejected the request", name)
	}
	var data []byte
	if r.StructuredContent != nil {
		data, err = json.Marshal(r.StructuredContent)
		if err != nil {
			return err
		}
	} else if len(r.Content) == 1 {
		if text, ok := r.Content[0].(*mcp.TextContent); ok {
			data = []byte(text.Text)
		}
	}
	if err := json.Unmarshal(data, dest); err != nil || string(data) == "null" {
		return fmt.Errorf("unexpected Linear MCP %s result", name)
	}
	return nil
}

// runAssignedDispatch is split out so tests can bypass the real dispatch runner.
var runAssignedDispatch = defaultAssignedDispatch

func defaultAssignedDispatch(ctx context.Context, cfg config.Config, opts AssignOptions, goal string) (LaunchResult, error) {
	quota, err := ReadHermesDispatchQuota(ctx, opts.QuotaProfile)
	if err != nil {
		return LaunchResult{}, err
	}
	ledger, err := OpenLedger(ctx, opts.LedgerPath)
	if err != nil {
		return LaunchResult{}, err
	}
	defer ledger.Close()
	f, err := os.Open(opts.WorkersFixture)
	if err != nil {
		return LaunchResult{}, fmt.Errorf("open worker inventory: %w", err)
	}
	defer f.Close()
	return LaunchDispatch(ctx, ledger, cfg, f, quota, opts.CheckoutRoot, opts.Job, opts.Worker, opts.Model, goal, opts.CursorAddOnOK)
}
