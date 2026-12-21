package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
)

// PublishedPR is the operator-visible outcome of publishing a dispatched run.
type PublishedPR struct {
	RunID  string `json:"run_id"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	PR     int    `json:"pr"`
	Head   string `json:"head"`
	URL    string `json:"url"`
	State  string `json:"state"`
}

// PublishOptions bounds a publish call.
type PublishOptions struct {
	RunID  string
	Title  string
	Body   string
	Base   string
	Draft  bool
	Author string
	Email  string
	// Issue is the Linear identifier (e.g. DEV-123) the run implements.
	// When set, the pushed branch is named temper/<issue>-<run-id> so
	// `handoff` can identify the issue from the branch unambiguously.
	// Without it the branch is temper/<run-id> and handoff rejects the PR
	// ("PR branch does not identify this Linear issue").
	Issue string
}

var branchRef = regexp.MustCompile(`^temper/[a-zA-Z0-9][a-zA-Z0-9._-]{0,255}$`)

// PublishPR commits a completed dispatched run's workspace, pushes its branch,
// and opens a GitHub PR through the user's authenticated `gh` CLI.
func PublishPR(ctx context.Context, cfg config.Config, root string, opts PublishOptions) (PublishedPR, error) {
	runner := func(ctx context.Context, name, cwd string, env []string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		if cwd != "" {
			cmd.Dir = cwd
		}
		if len(env) > 0 {
			cmd.Env = append(cmd.Environ(), env...)
		}
		return cmd.Output()
	}
	return publishPR(ctx, cfg, root, opts, runner)
}

type publishRunner func(ctx context.Context, name, cwd string, env []string, args ...string) ([]byte, error)

func publishPR(ctx context.Context, cfg config.Config, root string, opts PublishOptions, runCmd publishRunner) (PublishedPR, error) {
	if strings.TrimSpace(opts.RunID) == "" || strings.TrimSpace(opts.Title) == "" {
		return PublishedPR{}, fmt.Errorf("--run-id and --title are required")
	}
	base := strings.TrimSpace(opts.Base)
	if base == "" {
		return PublishedPR{}, fmt.Errorf("--base is required")
	}
	mgr, err := run.Open(cfg, root)
	if err != nil {
		return PublishedPR{}, err
	}
	defer mgr.Close()
	r, err := mgr.Store.GetRun(ctx, opts.RunID)
	if err != nil {
		return PublishedPR{}, fmt.Errorf("read run: %w", err)
	}
	if r.ID != opts.RunID {
		return PublishedPR{}, fmt.Errorf("stored run identifier does not match")
	}
	if r.State != run.StateCompleted {
		return PublishedPR{}, fmt.Errorf("run is not in %q state: %s", run.StateCompleted, r.State)
	}
	if strings.TrimSpace(r.Workspace) == "" {
		return PublishedPR{}, fmt.Errorf("run has no recorded workspace")
	}
	branch := "temper/" + r.ID
	if opts.Issue != "" {
		if !issueRef.MatchString(opts.Issue) || issueRef.FindString(opts.Issue) != opts.Issue {
			return PublishedPR{}, fmt.Errorf("--issue must be an exact Linear identifier such as VAL-123")
		}
		// Name the branch after the issue so `handoff` can identify it
		// unambiguously. The run UUID's dashes are stripped: handoff's
		// matcher scans [A-Z][A-Z0-9]*-[0-9]+ with boundary checks, and a
		// dashed UUID can produce a second boundary-valid match that makes
		// the branch ambiguous. A dashless UUID segment cannot match at all,
		// so VAL-<n> is provably the only match.
		branch = "temper/" + strings.ToLower(opts.Issue) + "-" + strings.ReplaceAll(r.ID, "-", "")
	}
	if !branchRef.MatchString(branch) {
		return PublishedPR{}, fmt.Errorf("invalid run branch")
	}
	current, err := runCmd(ctx, "git", r.Workspace, nil, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return PublishedPR{}, fmt.Errorf("read workspace branch: %w", err)
	}
	if strings.TrimSpace(string(current)) != branch {
		// Dispatch created the workspace on temper/<run-id>; rename it to
		// the issue-qualified name before pushing. A branch in any other
		// state is a real mismatch, not a rename candidate.
		if opts.Issue == "" || strings.TrimSpace(string(current)) != "temper/"+r.ID {
			return PublishedPR{}, fmt.Errorf("workspace is not on the expected %q branch", branch)
		}
		if _, err := runCmd(ctx, "git", r.Workspace, nil, "branch", "-m", branch); err != nil {
			return PublishedPR{}, fmt.Errorf("rename branch to %q for issue linkage: %w", branch, err)
		}
	}
	remoteOut, err := runCmd(ctx, "git", r.Workspace, nil, "remote", "get-url", "origin")
	if err != nil {
		return PublishedPR{}, fmt.Errorf("read origin remote: %w", err)
	}
	repo, err := parseGitHubOriginRepo(strings.TrimSpace(string(remoteOut)))
	if err != nil {
		return PublishedPR{}, err
	}
	if _, err := runCmd(ctx, "git", r.Workspace, nil, "add", "-A"); err != nil {
		return PublishedPR{}, fmt.Errorf("stage workspace changes: %w", err)
	}
	statusOut, err := runCmd(ctx, "git", r.Workspace, nil, "status", "--porcelain")
	if err != nil {
		return PublishedPR{}, fmt.Errorf("read workspace status: %w", err)
	}
	if strings.TrimSpace(string(statusOut)) != "" {
		// Inherit Git's identity and signing configuration unless the caller
		// explicitly overrides a name or email. Never retry a failed commit.
		var commitEnv []string
		if author := strings.TrimSpace(opts.Author); author != "" {
			commitEnv = append(commitEnv, "GIT_AUTHOR_NAME="+author, "GIT_COMMITTER_NAME="+author)
		}
		if email := strings.TrimSpace(opts.Email); email != "" {
			commitEnv = append(commitEnv, "GIT_AUTHOR_EMAIL="+email, "GIT_COMMITTER_EMAIL="+email)
		}
		message := opts.Title
		if strings.TrimSpace(opts.Body) != "" {
			message = opts.Title + "\n\n" + opts.Body
		}
		if _, err := runCmd(ctx, "git", r.Workspace, commitEnv, "commit", "-m", message); err != nil {
			return PublishedPR{}, fmt.Errorf("commit workspace changes: %w", err)
		}
	}
	headOut, err := runCmd(ctx, "git", r.Workspace, nil, "rev-parse", "HEAD")
	if err != nil {
		return PublishedPR{}, fmt.Errorf("read head SHA: %w", err)
	}
	head := strings.TrimSpace(string(headOut))
	if !gitHubHead.MatchString(head) {
		return PublishedPR{}, fmt.Errorf("head is not a canonical SHA: %q", head)
	}
	if _, err := runCmd(ctx, "git", r.Workspace, nil, "push", "-u", "origin", branch+":"+branch); err != nil {
		return PublishedPR{}, fmt.Errorf("push workspace branch: %w", err)
	}
	body := strings.TrimSpace(opts.Body)
	if body == "" {
		body = opts.Title
	}
	ghArgs := []string{"pr", "create", "-R", "github.com/" + repo, "--base", base, "--head", branch, "--title", opts.Title, "--body", body}
	if opts.Draft {
		ghArgs = append(ghArgs, "--draft")
	}
	createOut, err := runCmd(ctx, "gh", r.Workspace, nil, ghArgs...)
	if err != nil {
		return PublishedPR{}, fmt.Errorf("open pull request: %w", err)
	}
	// gh prints status lines then the PR URL on the final line.
	url := strings.TrimSpace(string(createOut))
	if lines := strings.Split(url, "\n"); len(lines) > 0 {
		url = strings.TrimSpace(lines[len(lines)-1])
	}
	number, err := parsePRNumberFromURL(url, repo)
	if err != nil {
		return PublishedPR{}, err
	}
	viewOut, err := runCmd(ctx, "gh", r.Workspace, nil, "pr", "view", strconv.Itoa(number), "-R", "github.com/"+repo, "--json", "number,headRefOid,headRefName,state,url")
	if err != nil {
		return PublishedPR{}, fmt.Errorf("verify pull request: %w", err)
	}
	var view struct {
		Number                              int
		State, HeadRefName, HeadRefOid, URL string
	}
	if err := json.Unmarshal(viewOut, &view); err != nil {
		return PublishedPR{}, fmt.Errorf("decode pull request: %w", err)
	}
	if view.Number != number || view.HeadRefName != branch || !gitHubHead.MatchString(view.HeadRefOid) || view.HeadRefOid != head {
		return PublishedPR{}, fmt.Errorf("GitHub did not confirm the expected pull request head")
	}
	return PublishedPR{
		RunID:  r.ID,
		Repo:   repo,
		Branch: branch,
		PR:     view.Number,
		Head:   view.HeadRefOid,
		URL:    view.URL,
		State:  view.State,
	}, nil
}

func parseGitHubOriginRepo(url string) (string, error) {
	if url == "" {
		return "", fmt.Errorf("empty origin remote URL")
	}
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/"} {
		if path, ok := strings.CutPrefix(url, prefix); ok {
			path = strings.TrimSuffix(path, ".git")
			if !strings.Contains(path, "/") {
				return "", fmt.Errorf("origin remote is not a GitHub owner/repo path: %q", url)
			}
			return path, nil
		}
	}
	return "", fmt.Errorf("origin remote is not a GitHub URL: %q", url)
}

var prURLPattern = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)/pull/(\d+)/?$`)

func parsePRNumberFromURL(url, repo string) (int, error) {
	m := prURLPattern.FindStringSubmatch(url)
	if m == nil {
		return 0, fmt.Errorf("gh did not return a GitHub pull request URL: %q", url)
	}
	if !strings.EqualFold(m[1], repo) {
		return 0, fmt.Errorf("pull request URL references a different repository: %q", url)
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n < 1 {
		return 0, fmt.Errorf("pull request URL has an invalid number: %q", url)
	}
	return n, nil
}