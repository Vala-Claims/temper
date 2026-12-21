package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Use stdin for the exact, previewed JSON; never expose evidence in argv.
func inlineAPI(ctx context.Context, endpoint string, payload *inlinePayload, dest any) error {
	args := []string{"api", endpoint}
	var input []byte
	if payload != nil {
		input, _ = json.Marshal(payload)
		args = append(args, "--method", "POST", "--input", "-")
	}
	args = append(args, "--hostname", "github.com")
	raw, truncated, err := runBoundedGhInput(ctx, 1<<20, input, args...)
	if err != nil {
		return fmt.Errorf("GitHub %s: %w", endpoint, err)
	}
	if truncated || json.Unmarshal([]byte(raw), dest) != nil {
		return fmt.Errorf("unverified response from GitHub %s", endpoint)
	}
	return nil
}

func (a reviewAdmission) endpoint() string {
	return fmt.Sprintf("repos/%s/pulls/%d", a.Repo, a.PR)
}

func (a reviewAdmission) verifyTarget(ctx context.Context, publisher string) error {
	var actor struct{ Login string }
	if err := inlineAPI(ctx, "user", nil, &actor); err != nil {
		return err
	}
	if !strings.EqualFold(actor.Login, publisher) {
		return fmt.Errorf("authenticated GitHub user is not the policy publisher")
	}
	var pr struct {
		Number     int
		State      string
		Draft      *bool
		User       struct{ Login string }
		Head, Base struct {
			SHA  string
			Repo struct {
				FullName string `json:"full_name"`
			}
		}
	}
	if err := inlineAPI(ctx, a.endpoint(), nil, &pr); err != nil {
		return err
	}
	if pr.Number != a.PR || pr.State != "open" || pr.Draft == nil || *pr.Draft || !strings.EqualFold(pr.User.Login, a.Author) ||
		pr.Head.SHA != a.Head || pr.Base.SHA != a.Base || !strings.EqualFold(pr.Head.Repo.FullName, a.Repo) || !strings.EqualFold(pr.Base.Repo.FullName, a.Repo) {
		return fmt.Errorf("PR target changed or untrusted; obtain a new review")
	}
	return nil
}

func (a reviewAdmission) postInline(ctx context.Context, publisher string, payload inlinePayload) (int64, error) {
	var created struct{ ID int64 }
	if err := inlineAPI(ctx, a.endpoint()+"/comments", &payload, &created); err != nil {
		return 0, err
	}
	if created.ID <= 0 {
		return 0, fmt.Errorf("missing GitHub comment ID")
	}
	var got struct {
		inlinePayload
		ID    int64
		User  struct{ Login string }
		PRURL string `json:"pull_request_url"`
	}
	endpoint := fmt.Sprintf("repos/%s/pulls/comments/%d", a.Repo, created.ID)
	if err := inlineAPI(ctx, endpoint, nil, &got); err != nil {
		return 0, err
	}
	if got.ID != created.ID || got.inlinePayload != payload || !strings.EqualFold(got.User.Login, publisher) || !strings.EqualFold(got.PRURL, "https://api.github.com/"+a.endpoint()) {
		return 0, fmt.Errorf("GitHub comment %d did not match preview", created.ID)
	}
	return created.ID, nil
}
