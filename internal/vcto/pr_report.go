package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Vala-Claims/temper/internal/prsandbox"
)

type reviewIdentity struct {
	Version int    `json:"version"`
	Repo    string `json:"repo"`
	PR      int    `json:"pr"`
	Head    string `json:"head"`
	RunID   string `json:"run_id"`
}

type reviewFinding struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Evidence string `json:"evidence"`
}

type reviewReport struct {
	reviewIdentity
	Result   string          `json:"result"`
	Findings []reviewFinding `json:"findings"`
}

// Require each exact key once. Decoding directly into a struct would silently
// accept case variants, duplicate keys and missing fields.
func reviewObject(data []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	end, err := d.Token()
	return len(fields) == 0 && err == nil && end == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

// repairReviewLocations validates each finding independently against the pinned
// diff. Findings whose location is not on an added line are dropped so one bad
// line does not discard valid findings from the same report; if none remain the
// report stays invalid. The repaired report file keeps the original identity and
// any extra fields (for example recheck resolutions) and is rewritten only when
// at least one finding was dropped.
func repairReviewLocations(ctx context.Context, job prsandbox.Job, workspace, path string, report *reviewReport, raw []byte) (bool, error) {
	if len(report.Findings) == 0 {
		return true, nil
	}
	valid := make([]reviewFinding, 0, len(report.Findings))
	for _, f := range report.Findings {
		if job.ReviewLocations(ctx, workspace, []prsandbox.Location{{Path: f.Path, Line: f.Line}}) {
			valid = append(valid, f)
		}
	}
	if len(valid) == 0 {
		return false, nil
	}
	if len(valid) == len(report.Findings) {
		return true, nil
	}
	report.Findings = valid
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return false, err
	}
	findings, err := json.Marshal(valid)
	if err != nil {
		return false, err
	}
	obj["findings"] = findings
	out, err := json.Marshal(obj)
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(path, append(out, '\n'), 0600); err != nil {
		return false, err
	}
	return true, nil
}

// readReviewReport verifies local syntax and identity. Callers must still
// verify the diff and current GitHub target before accepting either outcome.
func readReviewReport(path string, want reviewIdentity) (reviewReport, string) {
	data, err := prsandbox.ReadReport(path)
	if errors.Is(err, os.ErrNotExist) {
		return reviewReport{}, "missing"
	}
	if err != nil {
		return reviewReport{}, "invalid"
	}
	return parseReviewReport(data, want)
}

func parseReviewReport(data []byte, want reviewIdentity) (reviewReport, string) {
	var r reviewReport
	var raw json.RawMessage
	if !utf8.Valid(data) || !reviewObject(data, map[string]any{
		"version": &r.Version, "repo": &r.Repo, "pr": &r.PR, "head": &r.Head,
		"run_id": &r.RunID, "result": &r.Result, "findings": &raw,
	}) || r.reviewIdentity != want || r.Version != 1 || r.RunID == "" {
		return reviewReport{}, "invalid"
	}
	// Stop at the limit instead of expanding an untrusted array into memory.
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return reviewReport{}, "invalid"
	}
	r.Findings = []reviewFinding{}
	for d.More() {
		var f reviewFinding
		var item json.RawMessage
		if len(r.Findings) >= 100 || d.Decode(&item) != nil || !reviewObject(item, map[string]any{
			"path": &f.Path, "line": &f.Line, "severity": &f.Severity, "evidence": &f.Evidence,
		}) || f.Path == "" || f.Line <= 0 || len(f.Evidence) > 4096 || strings.TrimSpace(f.Evidence) == "" {
			return reviewReport{}, "invalid"
		}
		switch f.Severity {
		case "low", "medium", "high", "critical":
			r.Findings = append(r.Findings, f)
		default:
			return reviewReport{}, "invalid"
		}
	}
	if (len(r.Findings) == 0 && r.Result != "no_findings") || (len(r.Findings) > 0 && r.Result != "findings") {
		return reviewReport{}, "invalid"
	}
	return r, r.Result
}

func (id reviewIdentity) instructions(runID string) string {
	id.RunID = runID
	identity, _ := json.Marshal(id)
	return `
Write .temper-output/temper-pr-report.json (required, one JSON object up to 2 MiB, no fences). Markdown is optional. Copy every identity field below exactly into the top level and add only result and findings.
Use "result":"findings" with a findings array of 1-100 objects. Each must have exactly: path (repo-relative regular file), line (positive new-side line number added in temper-pr.diff), severity (low, medium, high or critical), evidence (specific nonblank explanation up to 4096 bytes). If the review found no issues, use "result":"no_findings","findings":[] explicitly. Never claim a clean review if unable to complete it.
Required report identity: ` + string(identity)
}

func (p *prExecution) checkReview(ctx context.Context, ledger *Ledger, d *prDecision, job PRJob, author, reviewer string) {
	d.ReportStatus = "invalid"
	if p.reportRejected {
		d.ReportReason = "unsafe or oversized report"
		return
	}
	id := *p.identity
	id.RunID = d.Launch.RunID
	path := filepath.Join(d.Launch.Workspace, "temper-pr-report.json")
	report, status := readReviewReport(path, id)
	switch status {
	case "missing":
		d.ReportStatus, d.ReportReason = "missing", "required JSON report absent"
		return
	case "findings", "no_findings":
		// Local syntax alone is not evidence of a current review.
	default:
		d.ReportReason = "invalid review contract or identity"
		return
	}
	if len(report.Findings) > 0 {
		raw, _, _ := auxReportBytes(path)
		ok, err := repairReviewLocations(ctx, p.job, d.Launch.Workspace, path, &report, raw)
		if err != nil {
			d.ReportReason = "could not repair review finding locations"
			return
		}
		if !ok {
			d.ReportReason = "unverified diff or invalid finding location"
			return
		}
	}
	current, snapshot, err := livePR(ctx, id.Repo, id.PR)
	if err != nil || !job.current(snapshot, time.Now()) || current.BaseRefOID != p.job.Base || *current.IsCrossRepository || current.Author.Login != author {
		d.ReportReason = "PR target changed or unavailable"
		return
	}
	admission, err := ledger.admitReviewStored(ctx, report, path, p.job.Base, author, reviewer)
	if err != nil {
		d.ReportReason = "could not journal accepted review evidence"
		return
	}
	for _, f := range report.Findings {
		d.FindingIDs = append(d.FindingIDs, newInlineComment(id, f).FindingID)
	}
	d.ReportStatus = status
	d.AcceptedReportPath = admission.Path
	if admission.MarkdownPath != "" {
		d.ReportPath, d.ReportPresent = admission.MarkdownPath, true
	}
	count := len(report.Findings)
	d.FindingCount = &count
}
