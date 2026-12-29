package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fibEstimates is the estimate set the sweep may write. Teams here use the
// small fibonacci points; anything else is a config error, never a silently
// rounded value.
var fibEstimates = map[int]bool{1: true, 2: true, 3: true, 5: true}

// triageSweepMaxIssues caps one sweep pass so a flooded triage column cannot
// stampede the enrichment model or the ledger in a single pass.
const triageSweepMaxIssues = 25

type nullableString string

func (n *nullableString) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*n = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	*n = nullableString(s)
	return nil
}

// TriageSweepOptions configures one headless sweep pass. Apply false means
// the pass reads, routes, and enriches (when configured) but never writes.
type TriageSweepOptions struct {
	Profile    string
	Teams      []string
	Routes     []config.VCTOTriageRoute
	Enricher   criterionGenerator
	Apply      bool
	LedgerPath string
}

// TriageSweepPlan is the per-pass rollup: every active Triage issue seen,
// with the candidate write (or its blockers) attached.
type TriageSweepPlan struct {
	GeneratedAt time.Time          `json:"generated_at"`
	Applied     bool               `json:"applied,omitempty"`
	Issues      []TriageSweepIssue `json:"issues"`
}

// TriageSweepIssue is the plan for one Triage issue: what routing decided
// (repository, owner, estimate), what enrichment would append, and which
// gates currently refuse the move to Todo.
type TriageSweepIssue struct {
	Issue             string    `json:"issue"`
	IssueUUID         string    `json:"issue_uuid,omitempty"`
	Title             string    `json:"title,omitempty"`
	Team              string    `json:"team,omitempty"`
	Repository        string    `json:"repository,omitempty"`
	Owner             string    `json:"owner,omitempty"`
	Estimate          int       `json:"estimate,omitempty"`
	GeneratedCriteria []string  `json:"generated_criteria,omitempty"`
	AppendedCriteria  bool      `json:"appended_criteria,omitempty"`
	TodoState         string    `json:"todo_state,omitempty"`
	Cycle             string    `json:"cycle,omitempty"`
	ExpectedUpdatedAt time.Time `json:"expected_updated_at"`
	Blockers          []string  `json:"blockers"`
}

// ValidateTriageConfig rejects sweep settings temper could never honor
// honestly: unknown estimate points, misformed owners, unroutable repos.
func ValidateTriageConfig(cfg config.VCTOTriage) error {
	if cfg.DefaultOwner != "" && !canonicalUUID(cfg.DefaultOwner) {
		return fmt.Errorf("vcto.triage.default_owner must be a canonical Linear user UUID")
	}
	if e := cfg.DefaultEstimate; e != 0 && !fibEstimates[e] {
		return fmt.Errorf("vcto.triage.default_estimate must be one of 1, 2, 3, 5")
	}
	for i, r := range cfg.Routes {
		if !repoPattern.MatchString(r.Repo) || !strings.Contains(r.Repo, "/") {
			return fmt.Errorf("vcto.triage.routes[%d].repo must be an OWNER/REPO pair", i)
		}
		if r.Owner != "" && !canonicalUUID(r.Owner) {
			return fmt.Errorf("vcto.triage.routes[%d].owner must be a canonical Linear user UUID", i)
		}
		if e := r.Estimate; e != 0 && !fibEstimates[e] {
			return fmt.Errorf("vcto.triage.routes[%d].estimate must be one of 1, 2, 3, 5", i)
		}
		// A catch-all route (no project/label) is allowed as fallback; it must be last.
	}
	if cfg.Enricher != nil && (cfg.Enricher.URL == "" || cfg.Enricher.Model == "") {
		return fmt.Errorf("vcto.triage.enricher requires url and model")
	}
	return nil
}

func canonicalUUID(s string) bool {
	u, err := uuid.Parse(s)
	return err == nil && u.String() == s
}

// SweepTriage runs one sweep pass against the authorized Linear MCP profile
// and, with Apply, the guarded write for every unblocked candidate.
func SweepTriage(ctx context.Context, opts TriageSweepOptions, cfg config.VCTOTriage, stderr io.Writer) (TriageSweepPlan, error) {
	transport, err := linearMCPTransport(ctx, opts.Profile, stderr)
	if err != nil {
		return TriageSweepPlan{}, err
	}
	session, err := openLinearMCPSession(ctx, transport)
	if err != nil {
		return TriageSweepPlan{}, err
	}
	defer session.Close()
	var ledger *Ledger
	if opts.Apply {
		ledger, err = OpenLedger(ctx, opts.LedgerPath)
		if err != nil {
			return TriageSweepPlan{}, err
		}
		defer ledger.Close()
	}
	return sweepTriage(ctx, session, opts, cfg, time.Now(), ledger)
}

// triageTeamPlan carries the once-per-team write targets: the unique
// unstarted Todo state and the unique current cycle.
type triageTeamPlan struct{ Todo, Cycle string }

// triageIssueCtx is the projection of one Linear issue the sweep needs.
type triageIssueCtx struct {
	Issue, UUID, TeamID, Title string
	StatusType                 string
	Description                string
	AssigneeID                 string
	CreatorID                  string
	CycleID                    string
	ProjectID, ProjectName     string
	Labels                     []string
	UpdatedAt                  time.Time
	ArchivedAt                 time.Time
	BlockedBy                  []string
	RelationsSeen              bool
}

func sweepTriage(ctx context.Context, caller linearToolCaller, opts TriageSweepOptions, cfg config.VCTOTriage,
	now time.Time, ledger *Ledger,
) (TriageSweepPlan, error) {
	plan := TriageSweepPlan{GeneratedAt: now.UTC()}
	if len(opts.Teams) == 0 {
		return plan, fmt.Errorf("sweep requires at least one Linear team")
	}
	for _, team := range opts.Teams {
		issues, err := listTriageIssues(ctx, caller, team)
		if err != nil {
			return plan, fmt.Errorf("sweep %s: %w", team, err)
		}
		teamPlan, err := teamTriaged(ctx, caller, team, now)
		if err != nil {
			return plan, fmt.Errorf("sweep %s: %w", team, err)
		}
		for i := range issues {
			if len(plan.Issues) >= triageSweepMaxIssues {
				return plan, nil
			}
			entry := sweepPlanIssue(ctx, opts, cfg, team, teamPlan, &issues[i], now)
			if opts.Apply && ledger != nil && len(entry.Blockers) == 0 {
				if err := applySweepEntry(ctx, caller, ledger, &entry, &issues[i]); err != nil {
					entry.Blockers = append(entry.Blockers, fmt.Sprintf("apply: %v", err))
				}
			}
			plan.Issues = append(plan.Issues, entry)
		}
	}
	return plan, nil
}

// teamTriaged resolves the once-per-team write targets: the unique
// unstarted Todo state and the unique current cycle.
func teamTriaged(ctx context.Context, caller linearToolCaller, team string, now time.Time) (triageTeamPlan, error) {
	var statuses []struct{ ID, Type, Name string }
	if err := readSweepTool(ctx, caller, "list_issue_statuses", map[string]any{"team": team}, &statuses); err != nil {
		return triageTeamPlan{}, err
	}
	plan := triageTeamPlan{}
	n := 0
	for _, s := range statuses {
		if s.Type == "unstarted" && strings.EqualFold(s.Name, "Todo") && s.ID != "" {
			plan.Todo, n = s.ID, n+1
		}
	}
	if n != 1 {
		return plan, fmt.Errorf("no unique unstarted Todo status for team")
	}
	var cycles []struct {
		ID               string
		IsCurrent        bool
		StartsAt, EndsAt time.Time
	}
	if err := readSweepTool(ctx, caller, "list_cycles", map[string]any{"teamId": team, "type": "current"}, &cycles); err != nil {
		return plan, err
	}
	m := 0
	for _, c := range cycles {
		if c.IsCurrent && c.ID != "" && !c.StartsAt.IsZero() && !now.Before(c.StartsAt) && now.Before(c.EndsAt) {
			plan.Cycle, m = c.ID, m+1
		}
	}
	if m != 1 {
		return plan, fmt.Errorf("no unique active cycle for team")
	}
	return plan, nil
}

// listTriageIssues pages the team's active Triage-status issues server-side.
func listTriageIssues(ctx context.Context, caller linearToolCaller, team string) ([]triageIssueCtx, error) {
	var out []triageIssueCtx
	cursor := ""
	for range 50 {
		args := map[string]any{
			"team": team, "limit": 100, "orderBy": "createdAt",
			"includeArchived": false, "includeSubTeams": false,
			"fields": []string{"id", "uuid", "title", "teamId", "status", "statusType", "description",
				"updatedAt", "archivedAt", "assigneeId", "createdById", "cycleId", "projectId", "project", "labels"},
		}
		if cursor != "" {
			args["cursor"] = cursor
		}
		page, err := readTriagePage(ctx, caller, args)
		if err != nil {
			return nil, err
		}
		out = append(out, page.issueRows...)
		if !page.HasNextPage {
			return out, nil
		}
		cursor = page.Cursor
		if cursor == "" {
			return nil, fmt.Errorf("Linear paged triage issues without a cursor")
		}
	}
	return nil, fmt.Errorf("triage scan exceeded page budget")
}

// triagePage is one list_issues page of triage candidates.
type triagePage struct {
	issueRows   []triageIssueCtx
	HasNextPage bool
	Cursor      string
}

func readTriagePage(ctx context.Context, caller linearToolCaller, args map[string]any) (triagePage, error) {
	var page struct {
		Issues []struct {
			ID, UUID, Title, TeamID, StatusType, Description nullableString
			UpdatedAt, ArchivedAt                            time.Time
			AssigneeID, CreatedByID, CycleID, ProjectID      nullableString
			Project                                          json.RawMessage
			Labels                                           json.RawMessage
		} `json:"issues"`
		HasNextPage bool   `json:"hasNextPage"`
		Cursor      string `json:"cursor"`
	}
	if err := readSweepTool(ctx, caller, "list_issues", args, &page); err != nil {
		return triagePage{}, err
	}
	out := triagePage{HasNextPage: page.HasNextPage, Cursor: page.Cursor}
	for _, row := range page.Issues {
		if row.StatusType != "triage" || !row.ArchivedAt.IsZero() {
			continue
		}
		issue := triageIssueCtx{
			Issue: string(row.ID), UUID: string(row.UUID), TeamID: string(row.TeamID), Title: string(row.Title),
			StatusType: string(row.StatusType), Description: string(row.Description),
			AssigneeID: string(row.AssigneeID), CreatorID: string(row.CreatedByID),
			CycleID: string(row.CycleID), ProjectID: string(row.ProjectID),
			UpdatedAt: row.UpdatedAt, ArchivedAt: row.ArchivedAt,
		}
		if len(row.Project) > 0 {
			var p struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				FullName string `json:"fullName"`
			}
			if err := json.Unmarshal(row.Project, &p); err == nil {
				issue.ProjectName = strOr(p.Name, p.FullName)
				if issue.ProjectID == "" {
					issue.ProjectID = p.ID
				}
			}
		}
		if len(row.Labels) > 0 {
			var labelStrs []string
			if json.Unmarshal(row.Labels, &labelStrs) == nil {
				issue.Labels = labelStrs
			} else {
				var labelObjs []struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(row.Labels, &labelObjs) == nil {
					for _, l := range labelObjs {
						if l.Name != "" {
							issue.Labels = append(issue.Labels, l.Name)
						}
					}
				}
			}
		}
		out.issueRows = append(out.issueRows, issue)
	}
	return out, nil
}

func strOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// routeResolve picks the repository, owner, and estimate for one issue from
// the configured routes, falling back to the defaults. The last return
// reports whether any route matched at all.
func routeResolve(row triageIssueCtx, cfg config.VCTOTriage) (repo, owner string, estimate int, routed bool) {
	for _, r := range cfg.Routes {
		if !routeMatches(row, r) {
			continue
		}
		return r.Repo, strOr(r.Owner, cfg.DefaultOwner), intOr(r.Estimate, cfg.DefaultEstimate), true
	}
	if cfg.DefaultRepo != "" {
		return cfg.DefaultRepo, cfg.DefaultOwner, intOr(cfg.DefaultEstimate, 1), true
	}
	return "", cfg.DefaultOwner, intOr(cfg.DefaultEstimate, 1), false
}

func routeMatches(row triageIssueCtx, r config.VCTOTriageRoute) bool {
	if r.Project != "" && !strings.EqualFold(r.Project, row.ProjectID) && !strings.EqualFold(r.Project, row.ProjectName) {
		return false
	}
	if r.Label != "" {
		hit := false
		for _, l := range row.Labels {
			if strings.EqualFold(l, r.Label) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

func intOr(value, fallback int) int {
	if value != 0 {
		return value
	}
	return fallback
}

// sweepPlanIssue routes, checks, and enriches one candidate. It never fails
// the sweep: every refusal lands in Blockers.
func sweepPlanIssue(ctx context.Context, opts TriageSweepOptions, cfg config.VCTOTriage,
	team string, teamPlan triageTeamPlan, row *triageIssueCtx, now time.Time,
) TriageSweepIssue {
	entry := TriageSweepIssue{
		Issue: row.Issue, IssueUUID: row.UUID, Title: row.Title, Team: team,
		ExpectedUpdatedAt: row.UpdatedAt,
		Blockers:          []string{},
	}
	if row.UUID == "" || row.UpdatedAt.IsZero() {
		entry.Blockers = append(entry.Blockers, "missing stable revision")
		return entry
	}
	repo, owner, estimate, routed := routeResolve(*row, cfg)
	if !routed {
		if cfg.DefaultOwner == "" && cfg.DefaultRepo == "" {
			entry.Blockers = append(entry.Blockers, "no configured route for this issue")
		}
		if repo == "" {
			entry.Blockers = append(entry.Blockers, "no repository route for this issue")
		}
	}
	if owner == "" {
		entry.Blockers = append(entry.Blockers, "no owner configured")
	}
	// Assignment order: an existing assignee is preserved (move
	// Triage→Todo for whoever owns it, don't steal a deliberate human
	// assignment); an unassigned issue lands on its creator (whoever
	// filed it); creatorless issues fall back to the routed/default
	// owner already resolved above.
	if row.AssigneeID != "" {
		owner = row.AssigneeID
	} else if row.CreatorID != "" {
		owner = row.CreatorID
	}
	if row.RelationsSeen && len(row.BlockedBy) > 0 {
		entry.Blockers = append(entry.Blockers, "has blocking dependencies")
	}
	entry.Repository, entry.Owner, entry.Estimate = repo, owner, estimate
	entry.TodoState, entry.Cycle = teamPlan.Todo, teamPlan.Cycle
	if len(entry.Blockers) > 0 {
		return entry
	}
	if hasAcceptanceCriteria(row.Description) {
		return entry
	}
	if opts.Enricher == nil {
		entry.Blockers = append(entry.Blockers, "missing acceptance criteria and no enricher configured")
		return entry
	}
	criteria, err := opts.Enricher.Criteria(ctx, row.Title, row.Description, entry.Repository)
	if err != nil {
		entry.Blockers = append(entry.Blockers, "enrichment unavailable: "+err.Error())
		return entry
	}
	entry.GeneratedCriteria = criteria
	entry.AppendedCriteria = opts.Apply
	return entry
}

// applySweepEntry performs the guarded write for one unblocked candidate and
// verifies it by read-back.
func applySweepEntry(ctx context.Context, caller linearToolCaller, ledger *Ledger,
	entry *TriageSweepIssue, row *triageIssueCtx,
) error {
	scope, err := Enroll([]string{"vcto/triage"}, []string{row.TeamID})
	if err != nil {
		return err
	}
	expected := entry.ExpectedUpdatedAt
	key := "triage:" + entry.IssueUUID + ":" + expected.UTC().Format(time.RFC3339Nano)
	claimed, err := ledger.ClaimAction(ctx, scope, key, "linear", time.Now().Add(time.Minute))
	if err != nil {
		return err
	}
	if !claimed {
		return fmt.Errorf("triage has already been attempted for this issue revision; inspect Linear before retrying")
	}
	// Preflight: the revision (and its routing inputs) must be unchanged so
	// a stale sweep plan cannot write over concurrent human edits.
	fresh, err := readTriageIssue(ctx, caller, entry.Issue, row.TeamID)
	if err != nil {
		// Nothing was written; release the claim so the next pass can
		// retry this revision instead of wedging it permanently.
		_, _ = ledger.ReleaseAction(ctx, scope, key, "linear")
		return fmt.Errorf("preflight could not verify issue; no update submitted: %w", err)
	}
	if fresh.UUID != entry.IssueUUID || !fresh.UpdatedAt.Equal(expected) || !fresh.RelationsSeen ||
		len(fresh.BlockedBy) > 0 {
		_, _ = ledger.ReleaseAction(ctx, scope, key, "linear")
		detail := "revision"
		switch {
		case fresh.UUID != entry.IssueUUID:
			detail = "uuid"
		case !fresh.UpdatedAt.Equal(expected):
			detail = "updatedAt"
		case !fresh.RelationsSeen:
			detail = "relations unseen"
		case len(fresh.BlockedBy) > 0:
			detail = "blockedBy"
		}
		return fmt.Errorf("issue or routing changed (%s) before updating; no update submitted", detail)
	}
	// Linear does not offer a compare-and-swap argument. Always read back,
	// even if save_issue times out or errors; never replay an uncertain write.
	save := map[string]any{
		"id": entry.IssueUUID, "assignee": entry.Owner,
		"state": entry.TodoState, "cycle": entry.Cycle,
	}
	// Story points are independent of urgency. Leave Linear priority untouched.
	if entry.Estimate != 0 {
		save["estimate"] = entry.Estimate
	}
	description := fresh.Description
	if entry.GeneratedCriteria != nil {
		description += criteriaSection(entry.GeneratedCriteria)
		save["description"] = description
	}
	_, _ = caller.CallTool(ctx, &mcp.CallToolParams{Name: "save_issue", Arguments: save})
	got, err := readTriageVerify(ctx, caller, entry.Issue, row.TeamID, entry.Estimate != 0)
	if err != nil {
		return fmt.Errorf("Linear update could not be verified; journal claim retained, inspect the issue before retrying: %w", err)
	}
	if got.StatusType != "unstarted" || !strings.EqualFold(got.Status, "Todo") || got.AssigneeID != entry.Owner ||
		got.CycleID != entry.Cycle {
		return fmt.Errorf("Linear shows a different state than the sweep wrote; journal claim retained")
	}
	if entry.Estimate != 0 {
		var estVal int
		if json.Unmarshal(got.Estimate, &estVal) != nil {
			var estObj struct {
				Value int `json:"value"`
			}
			if json.Unmarshal(got.Estimate, &estObj) == nil {
				estVal = estObj.Value
			}
		}
		if estVal != entry.Estimate {
			return fmt.Errorf("Linear estimate did not verify as %d; journal claim retained", entry.Estimate)
		}
	}
	if entry.GeneratedCriteria != nil && !hasAcceptanceCriteria(got.Description) {
		return fmt.Errorf("appended criteria did not verify; journal claim retained")
	}
	ok, err := ledger.FinishAction(ctx, scope, key, "linear", "verified")
	if err != nil || !ok {
		return fmt.Errorf("Linear shows the requested update, but the journal could not record verification; inspect before retrying")
	}
	return nil
}

// triageVerifyRow is the post-write read-back projection.
type triageVerifyRow struct {
	ID, UUID, TeamID, Status, StatusType, AssigneeID, CycleID, Description string
	Priority                                                               json.RawMessage
	Estimate                                                               json.RawMessage
}

func readTriageVerify(ctx context.Context, caller linearToolCaller, issue, team string, withEstimate bool) (triageVerifyRow, error) {
	fields := []string{"id", "uuid", "teamId", "status", "statusType", "assigneeId", "cycleId", "description"}
	if withEstimate {
		fields = append(fields, "estimate")
	}
	var got triageVerifyRow
	if err := readSweepTool(ctx, caller, "get_issue", map[string]any{"id": issue, "fields": fields}, &got); err != nil {
		return got, err
	}
	if got.ID != issue || got.TeamID != team {
		return got, fmt.Errorf("read-back returned a different issue")
	}
	if withEstimate && len(got.Estimate) == 0 {
		return got, fmt.Errorf("estimate field was not returned")
	}
	return got, nil
}

// readTriageIssue re-reads one issue with the preflight-relevant fields.
func readTriageIssue(ctx context.Context, caller linearToolCaller, issue, team string) (triageIssueCtx, error) {
	var row struct {
		ID, UUID, TeamID, StatusType, Description string
		UpdatedAt, ArchivedAt                     time.Time
		AssigneeID, CycleID                       string
		Relations                                 *struct {
			BlockedBy []struct {
				ID   string `json:"id"`
				UUID string `json:"uuid"`
			} `json:"blockedBy"`
		} `json:"relations"`
	}
	fields := []string{"id", "uuid", "teamId", "statusType", "description", "updatedAt", "archivedAt",
		"assigneeId", "cycleId", "relations"}
	if err := readSweepTool(ctx, caller, "get_issue", map[string]any{"id": issue, "fields": fields}, &row); err != nil {
		return triageIssueCtx{}, err
	}
	if row.TeamID != team {
		return triageIssueCtx{}, fmt.Errorf("issue moved to a different team")
	}
	out := triageIssueCtx{
		Issue: row.ID, UUID: row.UUID, TeamID: row.TeamID, StatusType: row.StatusType,
		Description: row.Description, UpdatedAt: row.UpdatedAt, ArchivedAt: row.ArchivedAt,
		AssigneeID: row.AssigneeID, CycleID: row.CycleID,
	}
	// The relations field is explicitly requested, and the tool rejects
	// unknown field names loudly — so a nil Relations here means the
	// issue genuinely has none (seen, nothing blocking), not that the
	// field went missing. Treating it as unseen wedged every
	// relationless issue at preflight permanently.
	out.RelationsSeen = true
	if row.Relations != nil {
		for _, b := range row.Relations.BlockedBy {
			out.BlockedBy = append(out.BlockedBy, strOr(b.UUID, b.ID))
		}
	}
	return out, nil
}

// readSweepTool is the read seam for the sweep: it permits the read tools
// the pass needs and rejects everything else, keeping the write path (a
// raw, verify-by-read-back save_issue call) the only mutation.
func readSweepTool(ctx context.Context, caller linearToolCaller, name string, args map[string]any, dest any) error {
	switch name {
	case "get_issue", "list_issues", "list_issue_statuses", "list_cycles":
	default:
		return fmt.Errorf("tool %s is not permitted in the triage sweep", name)
	}
	r, err := caller.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return fmt.Errorf("Linear MCP %s: %w", name, err)
	}
	if r == nil || r.IsError {
		var detail string
		if r != nil && len(r.Content) > 0 {
			if text, ok := r.Content[0].(*mcp.TextContent); ok {
				detail = text.Text
				if len(detail) > 500 {
					detail = detail[:500]
				}
			}
		}
		if detail != "" {
			return fmt.Errorf("Linear MCP %s rejected the request: %s", name, detail)
		}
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
		var preview string
		if data != nil && len(data) > 0 {
			preview = string(data)
			if len(preview) > 800 {
				preview = preview[:800]
			}
		}
		return fmt.Errorf("unexpected Linear MCP %s result: %v (data: %s)", name, err, preview)
	}
	return nil
}
