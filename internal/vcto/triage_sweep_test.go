package vcto

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const sweepUpdated = "2026-12-01T11:00:00Z"

// sweepCaller answers the read tools a sweep pass issues against one team.
// It is stateful: after save_issue, get_issue reports the written state so
// the post-write read-back can verify.
func sweepCaller(t *testing.T, calls *[]string) linearToolCaller {
	t.Helper()
	saved := false
	return toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		*calls = append(*calls, p.Name)
		switch p.Name {
		case "list_issues":
			page := map[string]any{"issues": []any{sweepRow()}, "hasNextPage": false}
			return toolResult(t, page), nil
		case "get_issue":
			row := sweepRow()
			if saved {
				row["status"], row["statusType"] = "Todo", "unstarted"
				row["assigneeId"] = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
				row["cycleId"] = "cycle-1"
				row["estimate"] = 2
				row["description"] = row["description"].(string) +
					"\n\n## Acceptance criteria\n\n- the thing works\n- a test covers it"
			}
			return toolResult(t, row), nil
		case "list_issue_statuses":
			return toolResult(t, []any{map[string]any{"id": "todo-state", "type": "unstarted", "name": "Todo"}}), nil
		case "list_cycles":
			return toolResult(t, []any{map[string]any{
				"id": "cycle-1", "isCurrent": true,
				"startsAt": "2026-11-30T00:00:00Z", "endsAt": "2026-12-14T00:00:00Z",
			}}), nil
		case "save_issue":
			args := p.Arguments.(map[string]any)
			if _, changed := args["priority"]; changed {
				t.Fatal("sweep must not change Linear priority")
			}
			if args["estimate"] != 2 {
				t.Fatalf("expected two points, got %v", args["estimate"])
			}
			saved = true
			return &mcp.CallToolResult{}, nil
		}
		t.Fatalf("unexpected tool call %s", p.Name)
		return nil, nil
	})
}

func sweepRow() map[string]any {
	return map[string]any{
		"id": "VAL-9", "uuid": "uuid-9", "title": "Swept work", "priority": 3, "teamId": "team-uuid-1",
		"status": "Triage", "statusType": "triage", "description": "Do the thing",
		"updatedAt": sweepUpdated, "assigneeId": "", "cycleId": "",
		"projectId": "", "labels": []any{}, "relations": map[string]any{"blockedBy": []any{}},
	}
}

func toolResult(t *testing.T, v any) *mcp.CallToolResult {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}
}

type fakeCriteria struct{ calls int }

func (f *fakeCriteria) Criteria(context.Context, string, string, string) ([]string, error) {
	f.calls++
	return []string{"the thing works", "a test covers it"}, nil
}

func TestTriageSweepPreview(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	calls := []string{}
	caller := sweepCaller(t, &calls)
	enricher := &fakeCriteria{}
	cfg := config.VCTOTriage{
		DefaultOwner:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		DefaultEstimate: 2,
		Routes: []config.VCTOTriageRoute{{
			Repo: "Sample/app",
		}},
	}
	plan, err := sweepTriage(context.Background(), caller, TriageSweepOptions{
		Teams: []string{"team-uuid-1"}, Enricher: enricher,
	}, cfg, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Issues) != 1 {
		t.Fatalf("plan %+v", plan)
	}
	got := plan.Issues[0]
	if got.Issue != "VAL-9" || got.IssueUUID != "uuid-9" || got.Repository != "Sample/app" {
		t.Fatalf("routing %+v", got)
	}
	if got.Owner != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" || got.Estimate != 2 {
		t.Fatalf("routing fields %+v", got)
	}
	encoded, err := json.Marshal(got)
	if err != nil || strings.Contains(string(encoded), `"priority":`) {
		t.Fatalf("preview must not propose a priority: %s (%v)", encoded, err)
	}
	if got.TodoState != "todo-state" || got.Cycle != "cycle-1" {
		t.Fatalf("team targets %+v", got)
	}
	if len(got.GeneratedCriteria) != 2 || got.AppendedCriteria {
		t.Fatalf("enrichment %+v", got)
	}
	if len(got.Blockers) != 0 {
		t.Fatalf("unexpected blockers: %v", got.Blockers)
	}
	if enricher.calls != 1 {
		t.Fatalf("enricher consulted %d times", enricher.calls)
	}
	for _, name := range []string{"list_issues", "list_issue_statuses", "list_cycles"} {
		if !contains(calls, name) {
			t.Fatalf("missing call %s: %v", name, calls)
		}
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func TestTriageSweepBlockers(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	calls := []string{}
	caller := sweepCaller(t, &calls)
	plan, err := sweepTriage(context.Background(), caller, TriageSweepOptions{
		Teams: []string{"team-uuid-1"},
	}, config.VCTOTriage{}, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := plan.Issues[0]
	want := []string{
		"no configured route for this issue",
		"no repository route for this issue",
		"no owner configured",
	}
	if len(got.Blockers) != len(want) {
		t.Fatalf("blockers %v", got.Blockers)
	}
	for i, w := range want {
		if got.Blockers[i] != w {
			t.Fatalf("blocker %d: got %q want %q", i, got.Blockers[i], w)
		}
	}
}

func TestTriageSweepApply(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	calls := []string{}
	caller := sweepCaller(t, &calls)
	enricher := &fakeCriteria{}
	cfg := config.VCTOTriage{
		DefaultOwner:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		DefaultEstimate: 2,
		Routes:          []config.VCTOTriageRoute{{Repo: "Sample/app"}},
	}
	ledger, err := OpenLedger(context.Background(), dir+"/vcto.db")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := sweepTriage(context.Background(), caller, TriageSweepOptions{
		Teams: []string{"team-uuid-1"}, Enricher: enricher, Apply: true,
	}, cfg, now, ledger)
	ledger.Close()
	if err != nil {
		t.Fatal(err)
	}
	got := plan.Issues[0]
	if !got.AppendedCriteria || len(got.Blockers) != 0 {
		t.Fatalf("apply plan %+v", got)
	}
	// The guarded chain: preflight get_issue, then save, then verify reads.
	saves := 0
	for _, c := range calls {
		if c == "save_issue" {
			saves++
		}
	}
	if saves != 1 {
		t.Fatalf("save_issue calls %d (%v)", saves, calls)
	}

	// A second pass on the same revision is refused: the claim exists.
	ledger, err = OpenLedger(context.Background(), dir+"/vcto.db")
	if err != nil {
		t.Fatal(err)
	}
	calls2 := []string{}
	caller2 := sweepCaller(t, &calls2)
	plan2, err := sweepTriage(context.Background(), caller2, TriageSweepOptions{
		Teams: []string{"team-uuid-1"}, Enricher: enricher, Apply: true,
	}, cfg, now, ledger)
	ledger.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(plan2.Issues[0].Blockers) == 0 || !strings.Contains(plan2.Issues[0].Blockers[len(plan2.Issues[0].Blockers)-1], "already been attempted") {
		t.Fatalf("second pass should refuse via claim: %+v", plan2.Issues[0].Blockers)
	}
	if saves2(t, calls2) != 0 {
		t.Fatal("no save may follow the retained claim")
	}
}

func TestTriageSweepApplyPreflightFailureReleasesClaim(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	stale := true
	saves := 0
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		switch p.Name {
		case "list_issues":
			return toolResult(t, map[string]any{"issues": []any{sweepRow()}, "hasNextPage": false}), nil
		case "get_issue":
			row := sweepRow()
			if stale {
				row["updatedAt"] = "2026-12-01T12:00:00Z" // revision moved since listing
			} else if saves > 0 {
				row["status"], row["statusType"] = "Todo", "unstarted"
				row["assigneeId"] = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
				row["cycleId"] = "cycle-1"
				row["estimate"] = 2
				row["description"] = row["description"].(string) +
					"\n\n## Acceptance criteria\n\n- the thing works\n- a test covers it"
			}
			return toolResult(t, row), nil
		case "list_issue_statuses":
			return toolResult(t, []any{map[string]any{"id": "todo-state", "type": "unstarted", "name": "Todo"}}), nil
		case "list_cycles":
			return toolResult(t, []any{map[string]any{
				"id": "cycle-1", "isCurrent": true,
				"startsAt": "2026-11-30T00:00:00Z", "endsAt": "2026-12-14T00:00:00Z",
			}}), nil
		case "save_issue":
			saves++
			return &mcp.CallToolResult{}, nil
		}
		t.Fatalf("unexpected tool call %s", p.Name)
		return nil, nil
	})
	cfg := config.VCTOTriage{
		DefaultOwner:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		DefaultEstimate: 2,
		Routes:          []config.VCTOTriageRoute{{Repo: "Sample/app"}},
	}
	ledger, err := OpenLedger(context.Background(), dir+"/vcto.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	opts := TriageSweepOptions{Teams: []string{"team-uuid-1"}, Enricher: &fakeCriteria{}, Apply: true}

	plan, err := sweepTriage(context.Background(), caller, opts, cfg, now, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if saves != 0 || len(plan.Issues[0].Blockers) == 0 ||
		!strings.Contains(plan.Issues[0].Blockers[len(plan.Issues[0].Blockers)-1], "issue or routing changed") {
		t.Fatalf("preflight pass should refuse without saving: saves=%d blockers=%v", saves, plan.Issues[0].Blockers)
	}

	// The revision is unchanged since listing, so the retry must claim
	// again (preflight failure released the claim) and apply.
	stale = false
	plan, err = sweepTriage(context.Background(), caller, opts, cfg, now, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if saves != 1 || !plan.Issues[0].AppendedCriteria || len(plan.Issues[0].Blockers) != 0 {
		t.Fatalf("retry should apply: saves=%d plan=%+v", saves, plan.Issues[0])
	}
}

// Relationless issues come back from get_issue with no relations field at
// all. That must read as "seen, nothing blocking", not as an unverifiable
// preflight — the latter wedged such issues permanently.
func TestTriageSweepApplyRelationlessIssue(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	saves := 0
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		row := sweepRow()
		delete(row, "relations")
		switch p.Name {
		case "list_issues":
			return toolResult(t, map[string]any{"issues": []any{row}, "hasNextPage": false}), nil
		case "get_issue":
			if saves > 0 {
				row["status"], row["statusType"] = "Todo", "unstarted"
				row["assigneeId"] = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
				row["cycleId"] = "cycle-1"
				row["estimate"] = 2
				row["description"] = row["description"].(string) +
					"\n\n## Acceptance criteria\n\n- the thing works\n- a test covers it"
			}
			return toolResult(t, row), nil
		case "list_issue_statuses":
			return toolResult(t, []any{map[string]any{"id": "todo-state", "type": "unstarted", "name": "Todo"}}), nil
		case "list_cycles":
			return toolResult(t, []any{map[string]any{
				"id": "cycle-1", "isCurrent": true,
				"startsAt": "2026-11-30T00:00:00Z", "endsAt": "2026-12-14T00:00:00Z",
			}}), nil
		case "save_issue":
			saves++
			return &mcp.CallToolResult{}, nil
		}
		t.Fatalf("unexpected tool call %s", p.Name)
		return nil, nil
	})
	cfg := config.VCTOTriage{
		DefaultOwner:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		DefaultEstimate: 2,
		Routes:          []config.VCTOTriageRoute{{Repo: "Sample/app"}},
	}
	ledger, err := OpenLedger(context.Background(), dir+"/vcto.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	plan, err := sweepTriage(context.Background(), caller, TriageSweepOptions{
		Teams: []string{"team-uuid-1"}, Enricher: &fakeCriteria{}, Apply: true,
	}, cfg, now, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if saves != 1 || !plan.Issues[0].AppendedCriteria || len(plan.Issues[0].Blockers) != 0 {
		t.Fatalf("relationless issue should apply: saves=%d plan=%+v", saves, plan.Issues[0])
	}
}

// A blockedBy seen only at preflight (the list tool cannot return
// relations) must refuse the write, name the condition, and release the
// claim so clearing the blocker lets a later pass apply.
func TestTriageSweepApplyBlockedByReleasesClaim(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	blocked := true
	saves := 0
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		switch p.Name {
		case "list_issues":
			return toolResult(t, map[string]any{"issues": []any{sweepRow()}, "hasNextPage": false}), nil
		case "get_issue":
			row := sweepRow()
			if blocked {
				row["relations"] = map[string]any{
					"blockedBy": []any{map[string]any{"id": "VAL-2", "uuid": "uuid-2"}},
				}
			} else if saves > 0 {
				row["status"], row["statusType"] = "Todo", "unstarted"
				row["assigneeId"] = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
				row["cycleId"] = "cycle-1"
				row["estimate"] = 2
				row["description"] = row["description"].(string) +
					"\n\n## Acceptance criteria\n\n- the thing works\n- a test covers it"
			}
			return toolResult(t, row), nil
		case "list_issue_statuses":
			return toolResult(t, []any{map[string]any{"id": "todo-state", "type": "unstarted", "name": "Todo"}}), nil
		case "list_cycles":
			return toolResult(t, []any{map[string]any{
				"id": "cycle-1", "isCurrent": true,
				"startsAt": "2026-11-30T00:00:00Z", "endsAt": "2026-12-14T00:00:00Z",
			}}), nil
		case "save_issue":
			saves++
			return &mcp.CallToolResult{}, nil
		}
		t.Fatalf("unexpected tool call %s", p.Name)
		return nil, nil
	})
	cfg := config.VCTOTriage{
		DefaultOwner:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		DefaultEstimate: 2,
		Routes:          []config.VCTOTriageRoute{{Repo: "Sample/app"}},
	}
	ledger, err := OpenLedger(context.Background(), dir+"/vcto.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	opts := TriageSweepOptions{Teams: []string{"team-uuid-1"}, Enricher: &fakeCriteria{}, Apply: true}

	plan, err := sweepTriage(context.Background(), caller, opts, cfg, now, ledger)
	if err != nil {
		t.Fatal(err)
	}
	last := plan.Issues[0].Blockers[len(plan.Issues[0].Blockers)-1]
	if saves != 0 || !strings.Contains(last, "issue or routing changed (blockedBy)") {
		t.Fatalf("blocked preflight should refuse naming blockedBy: saves=%d blockers=%v", saves, plan.Issues[0].Blockers)
	}

	blocked = false
	plan, err = sweepTriage(context.Background(), caller, opts, cfg, now, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if saves != 1 || len(plan.Issues[0].Blockers) != 0 {
		t.Fatalf("unblocked retry should apply: saves=%d plan=%+v", saves, plan.Issues[0])
	}
}

func saves2(_ *testing.T, calls []string) int {
	n := 0
	for _, c := range calls {
		if c == "save_issue" {
			n++
		}
	}
	return n
}

func TestTriageSweepRevisionChanged(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	base := sweepRow()
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		if p.Name == "list_issues" {
			return toolResult(t, map[string]any{"issues": []any{base}, "hasNextPage": false}), nil
		}
		if p.Name == "get_issue" {
			row := sweepRow()
			row["updatedAt"] = "2026-12-01T11:01:00Z" // edited mid-sweep: Linear bumps revision
			return toolResult(t, row), nil
		}
		if p.Name == "list_issue_statuses" || p.Name == "list_cycles" {
			return sweepCaller(t, &[]string{}).CallTool(context.Background(), p)
		}
		t.Fatalf("unexpected tool call %s", p.Name)
		return nil, nil
	})
	cfg := config.VCTOTriage{
		DefaultOwner: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		Routes:       []config.VCTOTriageRoute{{Repo: "Sample/app"}},
	}
	ledger, err := OpenLedger(context.Background(), dir+"/vcto.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	calls3 := []string{}
	enricher := &fakeCriteria{}
	guarded := wrapCaller(caller, &calls3)
	plan, err := sweepTriage(context.Background(), guarded, TriageSweepOptions{
		Teams: []string{"team-uuid-1"}, Apply: true, Enricher: enricher,
	}, cfg, now, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Issues) != 1 || len(plan.Issues[0].Blockers) == 0 ||
		!strings.Contains(plan.Issues[0].Blockers[0], "no update submitted") {
		t.Fatalf("revision guard refused: %+v", plan.Issues)
	}
}

// wrapCaller records the calls of an existing caller without changing its
// answers.
func wrapCaller(inner linearToolCaller, calls *[]string) linearToolCaller {
	return toolCall(func(ctx context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		*calls = append(*calls, p.Name)
		return inner.CallTool(ctx, p)
	})
}

func TestValidateTriageConfig(t *testing.T) {
	ok := config.VCTOTriage{
		DefaultOwner:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		DefaultEstimate: 2,
		Routes: []config.VCTOTriageRoute{
			{Repo: "Sample/app", Project: "Vala"},
			{Repo: "org/repo", Label: "infra", Owner: "bbbbbbbb-bbbb-cccc-dddd-eeeeeeeeeeee", Estimate: 5},
		},
	}
	if err := ValidateTriageConfig(ok); err != nil {
		t.Fatal(err)
	}
	bad := []struct {
		name string
		cfg  config.VCTOTriage
		want string
	}{
		{"owner", config.VCTOTriage{DefaultOwner: "james"}, "canonical Linear user UUID"},
		{"estimate", config.VCTOTriage{DefaultEstimate: 4}, "one of 1, 2, 3, 5"},
		{"route-repo", config.VCTOTriage{Routes: []config.VCTOTriageRoute{{Repo: "nope"}}}, "OWNER/REPO"},
		{"route-owner", config.VCTOTriage{Routes: []config.VCTOTriageRoute{{Repo: "o/r", Owner: "x"}}}, "canonical"},
		{"route-estimate", config.VCTOTriage{Routes: []config.VCTOTriageRoute{{Repo: "o/r", Estimate: 8}}}, "one of 1, 2, 3, 5"},
	}
	for _, c := range bad {
		if err := ValidateTriageConfig(c.cfg); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestSweepPlanIssueOwnerResolution(t *testing.T) {
	const (
		defOwner = "dddddddd-1111-2222-3333-444444444444"
		assignee = "aaaaaaaa-1111-2222-3333-444444444444"
		creator  = "bbbbbbbb-1111-2222-3333-444444444444"
	)
	cfg := config.VCTOTriage{
		DefaultOwner: defOwner,
		DefaultRepo:  "o/r",
		Routes:       []config.VCTOTriageRoute{{Repo: "o/r"}},
	}
	plan := triageTeamPlan{Todo: "todo-state", Cycle: "cycle-1"}
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		assignee string
		creator  string
		want     string
	}{
		{"assignee preserved over creator", assignee, creator, assignee},
		{"creator over default", "", creator, creator},
		{"default when neither", "", "", defOwner},
	}
	for _, c := range cases {
		row := &triageIssueCtx{
			Issue: "VAL-1", UUID: "uuid-1", TeamID: "team-1", Title: "t",
			StatusType: "triage", AssigneeID: c.assignee, CreatorID: c.creator,
			UpdatedAt: now,
		}
		entry := sweepPlanIssue(context.Background(), TriageSweepOptions{}, cfg, "team-1", plan, row, now)
		if entry.Owner != c.want {
			t.Errorf("%s: owner=%q want %q (blockers=%v)", c.name, entry.Owner, c.want, entry.Blockers)
		}
	}
}
