package vcto

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// IssueChoice is one open Linear issue from the last stored observation.
// Identifier is the human ref the write commands accept (VAL-123). Title
// and State are what the operator picks from.
type IssueChoice struct {
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
	State      string `json:"state"`
}

// IssueChoices lists open issues for an enrollment from the last complete
// observation. It never contacts Linear. Done and canceled issues are omitted.
func (l *Ledger) IssueChoices(ctx context.Context, scope Enrollment) ([]IssueChoice, error) {
	var data []byte
	err := l.db.QueryRowContext(ctx, `SELECT data FROM observations WHERE scope=?`, scope.key()).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no complete observation for this enrollment")
	}
	if err != nil {
		return nil, err
	}
	var o observation
	if err := json.Unmarshal(data, &o); err != nil {
		return nil, err
	}
	return issueChoices(o.Issues), nil
}

func issueChoices(rows []ObservedIssue) []IssueChoice {
	out := []IssueChoice{}
	for _, row := range rows {
		state := strings.ToLower(strings.TrimSpace(row.State))
		if state == "done" || state == "canceled" {
			continue
		}
		id := strings.TrimSpace(row.Identifier)
		title := strings.TrimSpace(row.Title)
		if id == "" || title == "" {
			continue
		}
		out = append(out, IssueChoice{Identifier: id, Title: title, State: state})
	}
	slices.SortFunc(out, func(a, b IssueChoice) int {
		if n := cmp.Compare(issueChoiceNumber(b.Identifier), issueChoiceNumber(a.Identifier)); n != 0 {
			return n
		}
		return cmp.Compare(a.Title, b.Title)
	})
	return out
}

func issueChoiceNumber(identifier string) int {
	_, rest, ok := strings.Cut(identifier, "-")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return 0
	}
	return n
}
