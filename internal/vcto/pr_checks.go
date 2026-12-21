package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	prChecksFileName       = "pr-checks.json"
	maxInvestigateContexts = 20
	maxCheckLogBytes       = 32 * 1024
	maxCheckFieldBytes     = 4096
	maxCheckAnnotations    = 50
)

var checkNodeIDPattern = regexp.MustCompile(`^[A-Za-z0-9_+/=-]+$`)

type prCheckAnnotation struct {
	Path            string `json:"path,omitempty"`
	StartLine       int    `json:"start_line,omitempty"`
	EndLine         int    `json:"end_line,omitempty"`
	AnnotationLevel string `json:"annotation_level,omitempty"`
	Title           string `json:"title,omitempty"`
	Message         string `json:"message,omitempty"`
}

type prCheckOutput struct {
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	Text    string `json:"text,omitempty"`
}

type prCheckDetails struct {
	NodeID      string              `json:"node_id"`
	Kind        string              `json:"kind"`
	Name        string              `json:"name"`
	Status      string              `json:"status,omitempty"`
	Conclusion  string              `json:"conclusion,omitempty"`
	State       string              `json:"state,omitempty"`
	DatabaseID  int64               `json:"database_id,omitempty"`
	WorkflowRun int64               `json:"workflow_run_id,omitempty"`
	Workflow    string              `json:"workflow,omitempty"`
	DetailsURL  string              `json:"details_url,omitempty"`
	Output      prCheckOutput       `json:"output,omitempty"`
	FailedSteps []string            `json:"failed_steps,omitempty"`
	LogStatus   string              `json:"log_status"`
	LogExcerpt  string              `json:"log_excerpt,omitempty"`
	Annotations []prCheckAnnotation `json:"annotations,omitempty"`
	Limitations []string            `json:"limitations,omitempty"`
}

type prChecksFile struct {
	SchemaVersion int              `json:"schema_version"`
	Repo          string           `json:"repo"`
	PR            int              `json:"pr"`
	Head          string           `json:"head"`
	Checks        []prCheckDetails `json:"checks"`
}

func fetchPRChecks(ctx context.Context, repo string, j PRJob) ([]prCheckDetails, error) {
	if j.Action != "investigate" {
		return nil, fmt.Errorf("check fetch requires an investigate job")
	}
	type sourceRef struct {
		kind, id, name, status, conclusion, state string
	}
	var refs []sourceRef
	seen := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(j.Sources)) {
		kind, id, ok := strings.Cut(key, ":")
		if !ok || (kind != "check" && kind != "status") || !checkNodeIDPattern.MatchString(id) {
			return nil, fmt.Errorf("investigate job has an invalid source key")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		v := j.Sources[key]
		refs = append(refs, sourceRef{kind: kind, id: id, name: v.Name, status: v.State, conclusion: v.Conclusion, state: v.State})
	}
	if len(refs) == 0 {
		return nil, fmt.Errorf("investigate job has no failing contexts")
	}
	if len(refs) > maxInvestigateContexts {
		return nil, fmt.Errorf("investigate job exceeds %d contexts", maxInvestigateContexts)
	}
	var checkIDs []string
	for _, r := range refs {
		if r.kind == "check" {
			checkIDs = append(checkIDs, r.id)
		}
	}
	type graphCheck struct {
		Typename   string `json:"__typename"`
		ID         string
		Name       string
		Status     string
		Conclusion string
		DetailsURL string
		DatabaseID int64
		CheckSuite struct {
			WorkflowRun *struct {
				DatabaseID int64 `json:"databaseId"`
				Workflow   *struct{ Name string }
			} `json:"workflowRun"`
		} `json:"checkSuite"`
	}
	byID := map[string]graphCheck{}
	if len(checkIDs) > 0 {
		quoted := make([]string, 0, len(checkIDs))
		for _, id := range checkIDs {
			quoted = append(quoted, `"`+id+`"`)
		}
		query := `query { nodes(ids: [` + strings.Join(quoted, ",") + `]) { __typename ... on CheckRun { id name status conclusion detailsUrl databaseId checkSuite { workflowRun { databaseId workflow { name } } } } } }`
		out, err := exec.CommandContext(ctx, "gh", "api", "graphql", "--hostname", "github.com", "-f", "query="+query).Output()
		if err != nil {
			return nil, fmt.Errorf("gh check read failed")
		}
		var page struct {
			Errors []json.RawMessage
			Data   struct{ Nodes []*graphCheck }
		}
		if json.Unmarshal(out, &page) != nil || len(page.Errors) != 0 || len(page.Data.Nodes) != len(checkIDs) {
			return nil, fmt.Errorf("invalid GitHub check response")
		}
		for _, n := range page.Data.Nodes {
			if n == nil || n.ID == "" || n.Typename != "CheckRun" || !checkNodeIDPattern.MatchString(n.ID) {
				return nil, fmt.Errorf("invalid GitHub check node")
			}
			if _, ok := byID[n.ID]; ok {
				return nil, fmt.Errorf("duplicate GitHub check node")
			}
			byID[n.ID] = *n
		}
	}
	result := make([]prCheckDetails, 0, len(refs))
	for _, r := range refs {
		c := prCheckDetails{NodeID: r.id, Kind: r.kind, Name: r.name, Status: r.status, Conclusion: r.conclusion, State: r.state, LogStatus: "not_applicable"}
		if r.kind == "status" {
			c.Limitations = append(c.Limitations, "legacy commit status has no check-run step logs")
			result = append(result, c)
			continue
		}
		g, ok := byID[r.id]
		if !ok {
			return nil, fmt.Errorf("GitHub check %s unavailable", r.id)
		}
		c.Name, c.Status, c.Conclusion, c.DetailsURL, c.DatabaseID = g.Name, g.Status, g.Conclusion, g.DetailsURL, g.DatabaseID
		if g.CheckSuite.WorkflowRun != nil {
			c.WorkflowRun = g.CheckSuite.WorkflowRun.DatabaseID
			if g.CheckSuite.WorkflowRun.Workflow != nil {
				c.Workflow = g.CheckSuite.WorkflowRun.Workflow.Name
			}
		}
		if c.DatabaseID > 0 {
			if detail, err := readCheckRunDetail(ctx, repo, c.DatabaseID); err == nil {
				c.Output = prCheckOutput{Title: limitCheckText(detail.Output.Title), Summary: limitCheckText(detail.Output.Summary), Text: limitCheckText(detail.Output.Text)}
				c.Annotations = detail.Annotations
			} else {
				c.Limitations = append(c.Limitations, "check-run annotations/output unavailable")
			}
		}
		if c.WorkflowRun > 0 && c.DatabaseID > 0 {
			excerpt, truncated, err := readCheckLog(ctx, repo, c.WorkflowRun, c.DatabaseID)
			if err != nil || strings.TrimSpace(excerpt) == "" {
				c.LogStatus = "unavailable"
				c.Limitations = append(c.Limitations, "failing-step logs unavailable or not accessible")
			} else {
				c.LogExcerpt = excerpt
				c.FailedSteps = extractFailedSteps(excerpt)
				if truncated {
					c.LogStatus = "truncated"
					c.Limitations = append(c.Limitations, "log excerpt truncated to 32 KiB")
				} else {
					c.LogStatus = "available"
				}
			}
		} else {
			c.LogStatus = "unavailable"
			c.Limitations = append(c.Limitations, "check is not an accessible Actions workflow job")
		}
		result = append(result, c)
	}
	return result, nil
}

type checkRunDetail struct {
	Output      prCheckOutput
	Annotations []prCheckAnnotation
}

func readCheckRunDetail(ctx context.Context, repo string, id int64) (checkRunDetail, error) {
	base := "repos/" + repo + "/check-runs/" + strconv.FormatInt(id, 10)
	raw, _, err := runBoundedGh(ctx, maxCheckFieldBytes*4, "api", base)
	if err != nil {
		return checkRunDetail{}, err
	}
	var detail struct {
		Output struct {
			Title   string `json:"title"`
			Summary string `json:"summary"`
			Text    string `json:"text"`
		} `json:"output"`
	}
	if json.Unmarshal([]byte(raw), &detail) != nil {
		return checkRunDetail{}, fmt.Errorf("invalid check-run detail")
	}
	var out checkRunDetail
	out.Output = prCheckOutput{Title: detail.Output.Title, Summary: detail.Output.Summary, Text: detail.Output.Text}
	rawAnn, _, err := runBoundedGh(ctx, maxCheckFieldBytes*4, "api", base+"/annotations")
	if err == nil {
		// The API uses snake_case for annotation fields; decode explicitly.
		var decoded []struct {
			Path            string `json:"path"`
			StartLine       int    `json:"start_line"`
			EndLine         int    `json:"end_line"`
			AnnotationLevel string `json:"annotation_level"`
			Title           string `json:"title"`
			Message         string `json:"message"`
		}
		if json.Unmarshal([]byte(rawAnn), &decoded) == nil {
			for i, a := range decoded {
				if i >= maxCheckAnnotations {
					break
				}
				out.Annotations = append(out.Annotations, prCheckAnnotation{
					Path: a.Path, StartLine: a.StartLine, EndLine: a.EndLine,
					AnnotationLevel: a.AnnotationLevel, Title: limitCheckText(a.Title), Message: limitCheckText(redactCILog(a.Message)),
				})
			}
		}
	}
	return out, nil
}

func readCheckLog(ctx context.Context, repo string, runID, jobID int64) (string, bool, error) {
	raw, truncated, err := runBoundedGh(ctx, maxCheckLogBytes, "run", "view", strconv.FormatInt(runID, 10), "--job", strconv.FormatInt(jobID, 10), "--log-failed", "-R", repo)
	if err != nil {
		return "", false, err
	}
	return redactCILog(raw), truncated, nil
}

func runBoundedGh(ctx context.Context, limit int, args ...string) (string, bool, error) {
	return runBoundedGhInput(ctx, limit, nil, args...)
}

func runBoundedGhInput(ctx context.Context, limit int, input []byte, args ...string) (string, bool, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(callCtx, "gh", args...)
	cmd.Stdin = bytes.NewReader(input)
	buf := &boundedBuffer{limit: limit}
	cmd.Stdout = buf
	cmd.Stderr = &boundedBuffer{limit: 2048}
	err := cmd.Run()
	if err != nil {
		if callCtx.Err() == context.DeadlineExceeded {
			return "", false, fmt.Errorf("gh timed out")
		}
		return "", false, fmt.Errorf("gh command failed")
	}
	return buf.String(), buf.truncated, nil
}

type boundedBuffer struct {
	bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.Len() < b.limit {
		remaining := b.limit - b.Len()
		if len(p) > remaining {
			_, _ = b.Buffer.Write(p[:remaining])
			b.truncated = true
		} else {
			_, _ = b.Buffer.Write(p)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

var ciSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(authorization\s*:\s*)(bearer\s+)?[^\s]+`),
	regexp.MustCompile(`(?i)(\b(?:token|secret|password|passwd|api[_-]?key|private[_-]?key|access[_-]?key)\b\s*[=:]\s*)[^\s,;]+`),
	regexp.MustCompile(`(ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{20,}|AKIA[0-9A-Z]{16})`),
}

func redactCILog(s string) string {
	for _, re := range ciSecretPatterns {
		if re.NumSubexp() >= 2 {
			s = re.ReplaceAllString(s, "${1}[redacted]")
		} else if re.NumSubexp() == 1 {
			s = re.ReplaceAllString(s, "${1}[redacted]")
		} else {
			s = re.ReplaceAllString(s, "[redacted]")
		}
	}
	return s
}

func limitCheckText(s string) string {
	s = redactCILog(s)
	if len(s) <= maxCheckFieldBytes {
		return s
	}
	b := []byte(s)[:maxCheckFieldBytes]
	for len(b) > 0 && !utf8Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b) + "\n[truncated]"
}

func utf8Valid(b []byte) bool {
	return strings.ToValidUTF8(string(b), "") == string(b)
}

func extractFailedSteps(logText string) []string {
	steps := []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(logText, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		step := strings.TrimSpace(parts[1])
		if step == "" || seen[step] {
			continue
		}
		seen[step] = true
		steps = append(steps, step)
		if len(steps) >= 10 {
			break
		}
	}
	return steps
}

func writePRChecks(root, repo string, pr int, head string, checks []prCheckDetails) error {
	if strings.TrimSpace(root) == "" || len(checks) == 0 {
		return fmt.Errorf("worktree and checks are required")
	}
	path := filepath.Join(root, prChecksFileName)
	data, err := json.MarshalIndent(prChecksFile{SchemaVersion: 1, Repo: repo, PR: pr, Head: head, Checks: checks}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
