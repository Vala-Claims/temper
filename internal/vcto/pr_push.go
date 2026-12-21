package vcto

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// PRPushPolicy grants fast-forward PR branch updates, independently of worker
// routes. Branches is an exact allowlist: every push names its own target.
type PRPushPolicy struct {
	Repo      string   `json:"repo"`
	Authors   []string `json:"authors"`
	Branches  []string `json:"branches"`
	AllowPush bool     `json:"allow_push"`
}

func (p *PRPushPolicy) UnmarshalJSON(data []byte) error {
	var next PRPushPolicy
	if !reviewObject(data, map[string]any{
		"repo": &next.Repo, "authors": &next.Authors,
		"branches": &next.Branches, "allow_push": &next.AllowPush,
	}) {
		return fmt.Errorf("invalid PR push policy")
	}
	*p = next
	return nil
}

// PRPushOptions selects one controller-verified remediation record and its PR.
type PRPushOptions struct {
	Repo, Checkout, DB, Evidence, Branch, ExpectedHead string
	PR                                                 int
	Policy                                             PRPushPolicy
	Apply                                              bool
}

// PRPushReport is the preview of the exact update and, on apply, its receipt.
type PRPushReport struct {
	Repo          string `json:"repo"`
	PR            int    `json:"pr"`
	Branch        string `json:"branch"`
	Remote        string `json:"remote"`
	Author        string `json:"author"`
	Head          string `json:"head"`
	Path          string `json:"path"`
	FindingID     string `json:"finding_id"`
	ReviewRun     string `json:"review_run"`
	Fixer         string `json:"fixer"`
	Reviewer      string `json:"reviewer"`
	DefaultBranch string `json:"default_branch"`
	Protected     bool   `json:"protected"`
	PatchSHA256   string `json:"patch_sha256"`
	CheckSHA256   string `json:"check_sha256"`
	Eligible      bool   `json:"eligible_for_push"`
	State         string `json:"state"`
	PushedSHA     string `json:"pushed_sha,omitempty"`
}

// The verification record is the controller-written JSON from a verified
// remediation run. Require the exact contract: a replaced or edited record
// must fail loudly, not decode with silent defaults.
func readPushEvidence(path string) (remediationEvidence, error) {
	var e remediationEvidence
	var run string
	var changes []string
	var output string
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return e, fmt.Errorf("verification record missing or unsafe")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return e, err
	}
	if !reviewObject(data, map[string]any{
		"job": &e.Job, "review_run": &e.ReviewRun, "finding_id": &e.FindingID,
		"reviewer": &e.Reviewer, "fixer": &e.Fixer, "head": &e.Head, "path": &e.Path,
		"state": &e.State, "check_sha256": &e.CheckSHA256, "patch_path": &e.PatchPath,
		"patch_sha256": &e.PatchSHA256, "evidence_path": &e.EvidencePath,
		"eligible_for_push": &e.Eligible,
		"run_id":            &run, "changed_files": &changes, "output": &output,
	}) {
		return e, fmt.Errorf("record is not the controller verification contract")
	}
	switch {
	case e.State != "passed" || !e.Eligible:
		return e, fmt.Errorf("verification state %q is not a passed, push-eligible fix", e.State)
	case !gitHubHead.MatchString(e.Head) || e.FindingID == "" || e.ReviewRun == "" || e.Reviewer == "" || e.Fixer == "":
		return e, fmt.Errorf("verification record is incomplete")
	case len(e.PatchSHA256) != 64 || len(e.CheckSHA256) != 64:
		return e, fmt.Errorf("verification record lacks the patch and check digests")
	}
	if !validPushPath(e.Path) {
		return e, fmt.Errorf("verification names an invalid path")
	}
	return e, nil
}

func validPushPath(p string) bool {
	if p == "" || len(p) > 4096 || !fs.ValidPath(p) || !filepath.IsLocal(p) ||
		strings.ContainsAny(p, "\\\x00\r\n\t") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		switch part {
		case ".git", ".temper", ".omp", ".env":
			return false
		}
		if strings.HasPrefix(part, ".env.") {
			return false
		}
	}
	return true
}

// The patch must still be the exact artifact the controller verified.
func readPushPatch(e remediationEvidence) ([]byte, error) {
	info, err := os.Lstat(e.PatchPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 32<<20 {
		return nil, fmt.Errorf("verified patch missing or unsafe")
	}
	data, err := os.ReadFile(e.PatchPath)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != e.PatchSHA256 {
		return nil, fmt.Errorf("patch digest does not match the verification record")
	}
	return data, nil
}

func gitQuiet(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// The checkout is the operator's trusted source of objects and push identity.
// The remote is shown in the preview so a repointed origin is visible before
// any authorization.
func pushCheckout(ctx context.Context, checkout string) (string, string, error) {
	root, err := filepath.Abs(checkout)
	if err != nil {
		return "", "", err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return "", "", err
	}
	top, err := gitQuiet(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil || top != root {
		return "", "", fmt.Errorf("checkout must be the root of a Git repository")
	}
	remote, err := gitQuiet(ctx, root, "remote", "get-url", "origin")
	if err != nil || remote == "" {
		return "", "", fmt.Errorf("checkout must have an origin remote")
	}
	return root, remote, nil
}

func pushAPI(ctx context.Context, endpoint string, dest any) error {
	raw, truncated, err := runBoundedGh(ctx, 1<<20, "api", endpoint, "--hostname", "github.com")
	if err != nil {
		return fmt.Errorf("GitHub %s: %w", endpoint, err)
	}
	if truncated || json.Unmarshal([]byte(raw), dest) != nil {
		return fmt.Errorf("unverified response from GitHub %s", endpoint)
	}
	return nil
}

// commitVerifiedPatch stages the exact verified diff as one commit on top of
// the pinned head, using the checkout's own identity and signing config.
func commitVerifiedPatch(ctx context.Context, root string, e remediationEvidence, patch []byte) (string, error) {
	parent, err := os.MkdirTemp("", "temper-push-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(parent)
	worktree := filepath.Join(parent, "wt")
	patchPath := filepath.Join(parent, "verified.patch")
	if err := os.WriteFile(patchPath, patch, 0600); err != nil {
		return "", err
	}
	if _, err := gitQuiet(ctx, root, "worktree", "add", "--detach", worktree, e.Head); err != nil {
		return "", fmt.Errorf("cannot stage a worktree at the verified head")
	}
	defer func() {
		_, _ = gitQuiet(context.Background(), root, "worktree", "remove", "--force", worktree)
	}()
	if _, err := gitQuiet(ctx, worktree, "apply", "--check", patchPath); err != nil {
		return "", fmt.Errorf("verified patch no longer applies at the pinned head")
	}
	if _, err := gitQuiet(ctx, worktree, "apply", patchPath); err != nil {
		return "", fmt.Errorf("cannot apply the verified patch")
	}
	if _, err := gitQuiet(ctx, worktree, "add", "--", e.Path); err != nil {
		return "", err
	}
	staged, err := gitQuiet(ctx, worktree, "diff", "--cached", "--name-only")
	if err != nil || staged != e.Path {
		return "", fmt.Errorf("staged changes do not match the verified path")
	}
	message := fmt.Sprintf("Apply verified Temper remediation\n\nFinding: %s\nReview run: %s\nFixer: %s; reviewer: %s\nPatch SHA-256: %s",
		e.FindingID, e.ReviewRun, e.Fixer, e.Reviewer, e.PatchSHA256)
	if _, err := gitQuiet(ctx, worktree, "commit", "-q", "-m", message); err != nil {
		return "", fmt.Errorf("cannot commit the verified fix: %w", err)
	}
	sha, err := gitQuiet(ctx, worktree, "rev-parse", "HEAD")
	if err != nil || !gitHubHead.MatchString(sha) {
		return "", fmt.Errorf("cannot verify the fix commit")
	}
	return sha, nil
}

// PushVerifiedFix previews or applies one fast-forward update of an open PR's
// own branch, bound to a controller-verified remediation record. Never a force
// push, never a protection bypass, never a merge; an uncertain outcome keeps
// its ledger claim for inspection instead of a blind retry.
func PushVerifiedFix(ctx context.Context, o PRPushOptions) (PRPushReport, error) {
	var out PRPushReport
	p := o.Policy
	if !p.AllowPush || !strings.EqualFold(p.Repo, o.Repo) || len(p.Authors) == 0 || len(p.Branches) == 0 ||
		o.PR < 1 || o.Evidence == "" || o.Checkout == "" {
		return out, fmt.Errorf("require an enrolled repository, PR, authors, approved branches, allow_push, checkout and evidence record")
	}
	if o.Apply && o.Branch == "" {
		return out, fmt.Errorf("--apply requires --branch from the preview")
	}
	if o.ExpectedHead != "" && !gitHubHead.MatchString(o.ExpectedHead) {
		return out, fmt.Errorf("invalid expected head")
	}
	scope, err := Enroll([]string{o.Repo}, []string{"pr-push"})
	if err != nil {
		return out, err
	}
	e, err := readPushEvidence(o.Evidence)
	if err != nil {
		return out, err
	}
	if o.ExpectedHead != "" && o.ExpectedHead != e.Head {
		return out, fmt.Errorf("expected head does not match the evidence")
	}
	patch, err := readPushPatch(e)
	if err != nil {
		return out, err
	}
	root, remote, err := pushCheckout(ctx, o.Checkout)
	if err != nil {
		return out, err
	}
	if _, err := gitQuiet(ctx, root, "cat-file", "-e", e.Head+"^{commit}"); err != nil {
		return out, fmt.Errorf("verified head is unavailable in the checkout")
	}
	target, _, err := livePR(ctx, o.Repo, o.PR)
	if err != nil {
		return out, err
	}
	author := strings.ToLower(target.Author.Login)
	if *target.IsCrossRepository {
		return out, fmt.Errorf("push refused: cross-repository (fork) heads are out of scope")
	}
	if !slices.Contains(p.Authors, author) {
		return out, fmt.Errorf("PR author is not enrolled for branch updates")
	}
	if target.HeadRefOID != e.Head {
		return out, fmt.Errorf("PR head moved past the verified fix; obtain new evidence")
	}
	branch := target.HeadRefName
	if o.Branch != "" && o.Branch != branch {
		return out, fmt.Errorf("live PR branch %q does not match --branch", branch)
	}
	if !slices.Contains(p.Branches, branch) {
		return out, fmt.Errorf("branch %q is not an approved branch in the push policy", branch)
	}
	var repoInfo struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := pushAPI(ctx, "repos/"+o.Repo, &repoInfo); err != nil {
		return out, err
	}
	var branchInfo struct {
		Protected bool `json:"protected"`
	}
	if err := pushAPI(ctx, "repos/"+o.Repo+"/branches/"+url.PathEscape(branch), &branchInfo); err != nil {
		return out, err
	}
	if repoInfo.DefaultBranch == "" || strings.EqualFold(repoInfo.DefaultBranch, branch) {
		return out, fmt.Errorf("push refused: target branch is the repository's default branch")
	}
	if branchInfo.Protected {
		return out, fmt.Errorf("push refused: target branch is protected")
	}
	out = PRPushReport{Repo: o.Repo, PR: o.PR, Branch: branch, Remote: remote, Author: author,
		Head: e.Head, Path: e.Path, FindingID: e.FindingID, ReviewRun: e.ReviewRun,
		Fixer: e.Fixer, Reviewer: e.Reviewer, DefaultBranch: repoInfo.DefaultBranch,
		Protected: branchInfo.Protected, PatchSHA256: e.PatchSHA256, CheckSHA256: e.CheckSHA256,
		Eligible: e.Eligible, State: "preview"}
	l, err := publicationLedger(o.DB, o.Apply)
	if err != nil {
		return out, err
	}
	defer l.Close()
	key := "push:" + e.FindingID
	if receipt, found, err := noticeOutcome(ctx, l, scope, key); err != nil {
		return out, err
	} else if found {
		// An empty or unverified receipt is a held claim from an uncertain
		// attempt, not success: refuse rather than blind-retry.
		if !gitHubHead.MatchString(receipt) {
			return out, fmt.Errorf("push already attempted; inspect the remote branch and the ledger before retrying")
		}
		out.State, out.PushedSHA = "already_pushed", receipt
		return out, nil
	}
	if !o.Apply {
		return out, nil
	}
	sha, err := commitVerifiedPatch(ctx, root, e, patch)
	if err != nil {
		return out, err
	}
	claimed, err := l.ClaimAction(ctx, scope, key, "controller", time.Now().Add(10*time.Minute))
	if err != nil {
		return out, err
	}
	if !claimed {
		return out, fmt.Errorf("push already attempted; inspect the remote branch and the ledger before retrying")
	}
	if _, err := gitQuiet(ctx, root, "push", "--quiet", "origin", sha+":refs/heads/"+branch); err != nil {
		return out, fmt.Errorf("fast-forward push refused (branch moved or rejected); claim retained for inspection: %w", err)
	}
	fields, err := gitQuiet(ctx, root, "ls-remote", "origin", "refs/heads/"+branch)
	if err != nil || len(strings.Fields(fields)) < 1 || strings.Fields(fields)[0] != sha {
		return out, fmt.Errorf("post-push read-back failed; inspect refs/heads/%s on the remote before retrying: %v", branch, err)
	}
	if ok, err := l.FinishAction(ctx, scope, key, "controller", sha); err != nil || !ok {
		return out, fmt.Errorf("pushed %s but could not journal the receipt; inspect the ledger", sha)
	}
	out.State, out.PushedSHA = "pushed", sha
	return out, nil
}
