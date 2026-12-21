package vcto

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/prsandbox"
)

// RemediationPolicy selects one actionable finding for one job. Manual mode
// binds an exact job/review_run/finding_id; auto mode selects the highest
// severity finding from the latest fresh accepted review at the PR head.
// Verify is static operator input, never populated from a worker or GitHub.
type RemediationPolicy struct {
	Mode      string `json:"mode,omitempty"`
	Job       string `json:"job,omitempty"`
	ReviewRun string `json:"review_run,omitempty"`
	FindingID string `json:"finding_id,omitempty"`
	Verify    string `json:"verify,omitempty"`
}

func (r *RemediationPolicy) auto() bool {
	return r != nil && strings.EqualFold(strings.TrimSpace(r.Mode), "auto")
}

func (r *RemediationPolicy) validate() error {
	if r == nil {
		return errors.New("require a remediation policy binding this job, review_run, finding_id and verification check")
	}
	mode := strings.ToLower(strings.TrimSpace(r.Mode))
	if mode != "" && mode != "manual" && mode != "auto" {
		return errors.New("remediation mode must be manual or auto")
	}
	if len(r.Verify) > 8192 || strings.ContainsRune(r.Verify, 0) {
		return errors.New("invalid remediation verification check")
	}
	if mode == "auto" {
		if strings.TrimSpace(r.Job) != "" || strings.TrimSpace(r.ReviewRun) != "" || strings.TrimSpace(r.FindingID) != "" {
			return errors.New("auto remediation takes no job, review_run or finding_id")
		}
		return nil
	}
	if r.Job == "" || r.ReviewRun == "" || r.FindingID == "" || strings.TrimSpace(r.Verify) == "" {
		return errors.New("require a remediation policy binding this job, review_run, finding_id and verification check")
	}
	return nil
}

type remediationEvidence struct {
	Job          string `json:"job"`
	ReviewRun    string `json:"review_run"`
	FindingID    string `json:"finding_id"`
	Reviewer     string `json:"reviewer"`
	Fixer        string `json:"fixer,omitempty"`
	Head         string `json:"head"`
	Path         string `json:"path"`
	State        string `json:"state"`
	CheckSHA256  string `json:"check_sha256"`
	PatchPath    string `json:"patch_path,omitempty"`
	PatchSHA256  string `json:"patch_sha256,omitempty"`
	EvidencePath string `json:"evidence_path,omitempty"`
	Eligible     bool   `json:"eligible_for_push"`
}

func currentChangeRequest(j PRJob, s prSnapshot) bool {
	requests := 0
	for key, source := range j.Sources {
		if source.State != "CHANGES_REQUESTED" || s.Items[key] != source {
			return false
		}
		if strings.HasPrefix(key, "review:") {
			requests++
		} else if key != "decision" {
			return false
		}
	}
	return requests == 1 && s.Items["decision"].State != "APPROVED"
}

func remediationSeverityRank(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

func (l *Ledger) selectRemediation(ctx context.Context, o PRDispatchOptions, j PRJob, p prTarget, s prSnapshot) (*remediationEvidence, prComment, error) {
	rule := o.Policy.Remediation
	if err := rule.validate(); err != nil {
		return nil, prComment{}, err
	}
	if !rule.auto() && rule.Job != j.ID {
		return nil, prComment{}, errors.New("require a remediation policy binding this job, review_run, finding_id and verification check")
	}
	if !currentChangeRequest(j, s) {
		return nil, prComment{}, errors.New("require one current, unambiguous change request")
	}
	if rec, ok, rerr := l.readPRCycle(ctx, o.Repo, j.Number); rerr == nil && ok && rec.Escalated {
		return nil, prComment{}, fmt.Errorf("remediation paused for this PR after %d cycle(s); inspect the recheck evidence and reset with temper vcto pr-cycles --reset", rec.Cycle)
	}
	scope, err := Enroll([]string{o.Repo}, []string{"pr-publish"})
	if err != nil {
		return nil, prComment{}, err
	}
	now := time.Now()
	if rule.auto() {
		a, report, found, err := l.latestReviewAdmission(ctx, o.Repo, j.Number)
		if err != nil {
			return nil, prComment{}, err
		}
		if !found || report.Result != "findings" || len(report.Findings) == 0 {
			return nil, prComment{}, errors.New("no accepted findings review available for auto remediation")
		}
		if a.PR != j.Number || a.Head != j.Head || a.Base != p.BaseRefOID || a.Author != p.Author.Login ||
			strings.TrimSpace(a.Reviewer) == "" || a.AcceptedAt.After(now) || now.Sub(a.AcceptedAt) >= 24*time.Hour {
			return nil, prComment{}, errors.New("stale or mismatched review admission")
		}
		candidates := slices.Clone(report.Findings)
		slices.SortStableFunc(candidates, func(x, y reviewFinding) int {
			if rx, ry := remediationSeverityRank(x.Severity), remediationSeverityRank(y.Severity); rx != ry {
				if rx < ry {
					return -1
				}
				return 1
			}
			if x.Path != y.Path {
				if x.Path < y.Path {
					return -1
				}
				return 1
			}
			if x.Line != y.Line {
				if x.Line < y.Line {
					return -1
				}
				return 1
			}
			return strings.Compare(x.Evidence, y.Evidence)
		})
		root, _, err := dispatchCheckout(ctx, o.Checkout, o.Repo)
		if err != nil {
			return nil, prComment{}, err
		}
		job := prsandbox.Job{Action: "review", Base: a.Base, Head: a.Head}
		var f reviewFinding
		foundLocation := false
		for _, cand := range candidates {
			if job.ReviewLocations(ctx, root, []prsandbox.Location{{Path: cand.Path, Line: cand.Line}}) {
				f, foundLocation = cand, true
				break
			}
		}
		if !foundLocation {
			return nil, prComment{}, errors.New("no actionable finding on an added line of this PR")
		}
		fid := newInlineComment(a.reviewIdentity, f).FindingID
		e := &remediationEvidence{Job: j.ID, Head: j.Head, ReviewRun: a.RunID, Reviewer: a.Reviewer, FindingID: fid,
			Path: f.Path, CheckSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(rule.Verify))), State: "not_run"}
		return e, prComment{Kind: "finding", NodeID: fid, Body: f.Evidence, Path: f.Path, Line: f.Line}, nil
	}
	a, report, err := l.acceptedReview(ctx, scope, o.Repo, rule.ReviewRun)
	if err != nil {
		return nil, prComment{}, err
	}
	if a.PR != j.Number || a.Head != j.Head || a.Base != p.BaseRefOID || a.Author != p.Author.Login ||
		strings.TrimSpace(a.Reviewer) == "" || a.AcceptedAt.After(now) || now.Sub(a.AcceptedAt) >= 24*time.Hour {
		return nil, prComment{}, errors.New("stale or mismatched review admission")
	}
	var matches []reviewFinding
	for _, f := range report.Findings {
		if newInlineComment(a.reviewIdentity, f).FindingID == rule.FindingID {
			matches = append(matches, f)
		}
	}
	if len(matches) != 1 {
		return nil, prComment{}, errors.New("missing or ambiguous finding in accepted review")
	}
	f := matches[0]
	// Validate the finding against the pinned diff in the operator checkout.
	// The admitted report path itself need not live in a Git repository.
	root, _, err := dispatchCheckout(ctx, o.Checkout, o.Repo)
	if err != nil {
		return nil, prComment{}, err
	}
	job := prsandbox.Job{Action: "review", Base: a.Base, Head: a.Head}
	if !job.ReviewLocations(ctx, root, []prsandbox.Location{{Path: f.Path, Line: f.Line}}) {
		return nil, prComment{}, errors.New("finding is not on an added line of this PR")
	}
	e := &remediationEvidence{Job: j.ID, Head: j.Head, ReviewRun: a.RunID, Reviewer: a.Reviewer, FindingID: rule.FindingID,
		Path: f.Path, CheckSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(rule.Verify))), State: "not_run"}
	return e, prComment{Kind: "finding", NodeID: rule.FindingID, Body: f.Evidence, Path: f.Path, Line: f.Line}, nil
}

// A remediation worker must not be the reviewer under a second worker ID.
func (p *prPool) withoutReviewer(reviewer string) *prPool {
	filtered := *p
	filtered.eligible = slices.DeleteFunc(slices.Clone(p.eligible), func(w WorkerStatus) bool {
		return strings.EqualFold(strings.TrimSpace(w.Identity), strings.TrimSpace(reviewer))
	})
	return &filtered
}

func remediationPatch(ctx context.Context, workspace, head, path string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", workspace, "--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--binary", "--no-color", head, "--", path)
	buf := &boundedBuffer{limit: 32 << 20}
	cmd.Stdout = buf
	if err := cmd.Run(); err != nil || buf.truncated || buf.Len() == 0 {
		return nil, errors.New("empty, oversized or unavailable remediation patch")
	}
	return buf.Bytes(), nil
}

// Only the controller can produce this record. Keep test output outside the
// worktree, including on failure. A passed check is not permission to push.
func verifyLocalFix(ctx context.Context, o PRDispatchOptions, j PRJob, p prTarget, d *prDecision) error {
	e := d.Verification
	e.State = "failed"
	d.RemediationOutcome, d.RemediationReason = "failed", "unexpected changes outside the selected finding path"
	workspace := d.Launch.Workspace
	var patch []byte
	if len(d.ChangedFiles) == 1 && d.ChangedFiles[0] == e.Path {
		var patchErr error
		patch, patchErr = remediationPatch(ctx, workspace, j.Head, e.Path)
		if patchErr != nil {
			d.RemediationReason = patchErr.Error()
		}
	}
	var output string
	if len(patch) > 0 {
		dir, err := os.MkdirTemp(filepath.Dir(o.DB), "remediation-")
		if err != nil {
			return err
		}
		e.PatchPath, e.EvidencePath = filepath.Join(dir, "fix.patch"), filepath.Join(dir, "verification.json")
		e.PatchSHA256 = fmt.Sprintf("%x", sha256.Sum256(patch))
		if err := os.WriteFile(e.PatchPath, patch, 0600); err != nil {
			return err
		}
		if o.Policy.Remediation.auto() && strings.TrimSpace(o.Policy.Remediation.Verify) == "" {
			latest, s, err := livePR(ctx, o.Repo, j.Number)
			after, diffErr := remediationPatch(ctx, workspace, j.Head, e.Path)
			if err != nil || !j.current(s, time.Now()) || !currentChangeRequest(j, s) || *latest.IsCrossRepository || latest.Author.Login != p.Author.Login || latest.BaseRefOID != p.BaseRefOID || diffErr != nil || sha256.Sum256(after) != sha256.Sum256(patch) {
				e.State, d.RemediationReason = "superseded", "target, request or patch changed or unavailable during verification"
			} else {
				e.State, e.Eligible = "not_run", false
				d.RemediationOutcome, d.RemediationReason = "completed", ""
			}
			return retainVerification(o, e, d, output)
		}
		verify := o.verify
		if verify == nil {
			verify = prsandbox.Verify
		}
		var checkErr error
		output, checkErr = verify(ctx, workspace, o.Policy.Remediation.Verify)
		d.RemediationReason = "isolated verification did not pass"
		switch {
		case ctx.Err() != nil || errors.Is(checkErr, context.Canceled) || errors.Is(checkErr, context.DeadlineExceeded):
			e.State, d.RemediationReason = "cancelled", "verification cancelled or timed out"
		case checkErr == nil:
			latest, s, err := livePR(ctx, o.Repo, j.Number)
			after, diffErr := remediationPatch(ctx, workspace, j.Head, e.Path)
			if err != nil || !j.current(s, time.Now()) || !currentChangeRequest(j, s) || *latest.IsCrossRepository || latest.Author.Login != p.Author.Login || latest.BaseRefOID != p.BaseRefOID || diffErr != nil || sha256.Sum256(after) != sha256.Sum256(patch) {
				e.State, d.RemediationReason = "superseded", "target, request or patch changed or unavailable during verification"
			} else {
				e.State, e.Eligible = "passed", true
				d.RemediationOutcome, d.RemediationReason = "completed", ""
			}
		}
	}
	return retainVerification(o, e, d, output)
}

func retainVerification(o PRDispatchOptions, e *remediationEvidence, d *prDecision, output string) error {
	if e.EvidencePath == "" {
		dir, err := os.MkdirTemp(filepath.Dir(o.DB), "remediation-")
		if err != nil {
			return err
		}
		e.EvidencePath = filepath.Join(dir, "verification.json")
	}
	data, err := json.Marshal(struct {
		*remediationEvidence
		Run     string   `json:"run_id"`
		Changes []string `json:"changed_files"`
		Output  string   `json:"output"`
	}{e, d.Launch.RunID, d.ChangedFiles, redactCILog(output)})
	if err == nil {
		err = os.WriteFile(e.EvidencePath, data, 0600)
	}
	if err != nil {
		e.Eligible, e.State = false, "failed"
		return fmt.Errorf("retain verification evidence: %w", err)
	}
	return nil
}
