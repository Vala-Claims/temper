package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// PRHandoff describes an operator-scoped transfer from implementation to review.
type PRHandoff struct {
	Issue             string    `json:"issue"`
	Repository        string    `json:"repository"`
	PR                int       `json:"pr"`
	Head              string    `json:"head"`
	URL               string    `json:"url"`
	ExpectedUpdatedAt time.Time `json:"expected_updated_at"`
	State             string    `json:"state"`
}

type handoffIssue struct {
	ID, UUID, TeamID, Status, StatusType, AssigneeID string
	ArchivedAt, UpdatedAt                            time.Time
	Attachments                                      []struct{ URL string }
}

type handoffPR struct {
	Number                         int
	State, HeadRefName, HeadRefOid string
	IsDraft                        bool
}

// HandoffPR previews or applies an exact-head PR link and In Review transition.
func HandoffPR(ctx context.Context, ledger *Ledger, profile, issue, team, repo, owner string, number int, head string, expected time.Time, stderr io.Writer) (PRHandoff, error) {
	if owner == "" {
		return PRHandoff{}, fmt.Errorf("team and owner must be canonical Linear UUIDs")
	}
	return handoffWithOptionalOwner(ctx, ledger, profile, issue, team, repo, owner, number, head, expected, stderr)
}

func handoffWithOptionalOwner(ctx context.Context, ledger *Ledger, profile, issue, team, repo, owner string, number int, head string, expected time.Time, stderr io.Writer) (PRHandoff, error) {
	if number < 1 || !gitHubHead.MatchString(head) {
		return PRHandoff{}, fmt.Errorf("positive PR number and exact head SHA required")
	}
	if owner != "" && !nonzeroLinearUUID(owner) {
		return PRHandoff{}, fmt.Errorf("team and owner must be canonical Linear UUIDs")
	}
	s, err := openIssueSession(ctx, profile, issue, team, repo, stderr)
	if err != nil {
		return PRHandoff{}, err
	}
	defer s.Close()
	read := func(ctx context.Context) (handoffPR, error) {
		var p handoffPR
		raw, err := exec.CommandContext(ctx, "gh", "pr", "view", strconv.Itoa(number), "-R", "github.com/"+repo, "--json", "number,state,isDraft,headRefName,headRefOid").Output()
		if err != nil {
			return p, fmt.Errorf("read GitHub PR: %w", err)
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return p, fmt.Errorf("decode GitHub PR: %w", err)
		}
		return p, nil
	}
	return handoffPRToLinear(ctx, ledger, s, read, issue, team, repo, owner, number, head, expected)
}

func handoffPRToLinear(ctx context.Context, ledger *Ledger, caller linearToolCaller, readPR func(context.Context) (handoffPR, error), issue, team, repo, owner string, number int, head string, expected time.Time) (PRHandoff, error) {
	out := PRHandoff{Issue: issue, Repository: repo, PR: number, Head: head, URL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, number), State: "preview"}
	verifyPR := func() error {
		p, err := readPR(ctx)
		if err != nil {
			return err
		}
		if p.Number != number || p.HeadRefOid != head || p.State != "OPEN" || p.IsDraft {
			return fmt.Errorf("PR must be open, non-draft and at the expected head")
		}
		refs := branchRefIDs(p.HeadRefName)
		if branchIssue(p.HeadRefName, refs) != issue {
			return fmt.Errorf("PR branch does not identify this Linear issue unambiguously")
		}
		return nil
	}
	if err := verifyPR(); err != nil {
		return out, err
	}
	readIssue := func(id string) (handoffIssue, error) {
		var row handoffIssue
		err := readTriageTool(ctx, caller, "get_issue", map[string]any{"id": id, "fields": []string{"id", "uuid", "teamId", "status", "statusType", "assigneeId", "updatedAt", "archivedAt", "attachments"}}, &row)
		if err != nil {
			return row, err
		}
		if !nonzeroLinearUUID(row.UUID) || row.ID != issue || row.TeamID != team || (owner != "" && row.AssigneeID != owner) || row.UpdatedAt.IsZero() || !row.ArchivedAt.IsZero() {
			return row, fmt.Errorf("Linear issue does not match the requested team and owner or is not active")
		}
		return row, nil
	}
	linked := func(row handoffIssue) bool {
		for _, a := range row.Attachments {
			if strings.EqualFold(strings.TrimRight(a.URL, "/"), out.URL) {
				return true
			}
		}
		return false
	}
	row, err := readIssue(issue)
	if err != nil {
		return out, err
	}
	// Dispatch may omit the pin. Bind the existing Linear assignee for
	// preflight and read-back, independently of GitHub author and builder.
	if owner == "" {
		if !nonzeroLinearUUID(row.AssigneeID) {
			return out, fmt.Errorf("handoff requires an existing Linear assignee UUID")
		}
		owner = row.AssigneeID
	}
	out.ExpectedUpdatedAt = row.UpdatedAt
	if row.StatusType != "started" || (!strings.EqualFold(row.Status, "In Progress") && !strings.EqualFold(row.Status, "In Review")) {
		return out, fmt.Errorf("handoff requires an In Progress or In Review issue")
	}
	if strings.EqualFold(row.Status, "In Review") && linked(row) {
		out.State = "already_linked"
		return out, nil
	}
	var statuses []struct{ ID, Name, Type string }
	if err := readTriageTool(ctx, caller, "list_issue_statuses", map[string]any{"team": team}, &statuses); err != nil {
		return out, err
	}
	state := ""
	for _, s := range statuses {
		if s.Type == "started" && strings.EqualFold(s.Name, "In Review") && s.ID != "" {
			if state != "" {
				return out, fmt.Errorf("no unique In Review status")
			}
			state = s.ID
		}
	}
	if state == "" {
		return out, fmt.Errorf("no unique In Review status")
	}
	if ledger == nil {
		return out, nil
	}
	// A zero expected revision pins the just-read row (single-call automation
	// consumers); the preflight re-read below still guards against changes
	// between this read and the write. The CLI two-step flow always passes
	// the preview's revision explicitly.
	if expected.IsZero() {
		expected = row.UpdatedAt
	}
	if !row.UpdatedAt.Equal(expected) {
		return out, fmt.Errorf("issue revision differs from the preview; rerun without --apply")
	}
	scope, err := Enroll([]string{repo}, []string{team})
	if err != nil {
		return out, err
	}
	key := fmt.Sprintf("handoff:%s:%d", row.UUID, number)
	ok, err := ledger.ClaimAction(ctx, scope, key, "linear", time.Now().Add(time.Minute))
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("handoff already attempted for this PR and issue; inspect Linear before retrying")
	}
	if err := verifyPR(); err != nil {
		return out, err
	}
	latest, err := readIssue(row.UUID)
	if err != nil {
		return out, err
	}
	if latest.UUID != row.UUID || !latest.UpdatedAt.Equal(expected) || latest.Status != row.Status || latest.StatusType != row.StatusType {
		return out, fmt.Errorf("issue changed during preflight; no update submitted")
	}
	args := map[string]any{"id": row.UUID, "state": state}
	if !linked(latest) {
		args["links"] = []map[string]string{{"url": out.URL, "title": fmt.Sprintf("GitHub PR #%d", number)}}
	}
	_, _ = caller.CallTool(ctx, &mcp.CallToolParams{Name: "save_issue", Arguments: args})
	got, err := readIssue(row.UUID)
	if err != nil || got.UUID != row.UUID || got.StatusType != "started" || !strings.EqualFold(got.Status, "In Review") || !linked(got) {
		return out, fmt.Errorf("handoff could not be verified; journal claim retained")
	}
	if err := verifyPR(); err != nil {
		return out, fmt.Errorf("PR changed during the Linear update; inspect the handoff: %w", err)
	}
	ok, err = ledger.FinishAction(ctx, scope, key, "linear", "verified")
	if err != nil || !ok {
		return out, fmt.Errorf("Linear handoff verified but could not record the journal outcome")
	}
	out.State = "linked"
	return out, nil
}
