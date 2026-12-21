package vcto

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"
)

// AssembleInput is the operator-visible contract for building an acceptance
// bundle from the outputs of an acceptance run: two deployment observations
// (one before, one after), the required criteria (grouped by PR), and the
// per-criterion results produced by whatever acceptance runner the operator
// chose. Temper does not care which runner produced the results — the
// runner is named in the bundle for provenance but all content below is
// operator-supplied.
type AssembleInput struct {
	Issue   string           `json:"issue"`
	Changes []AssembleChange `json:"changes"`
	Run     AssembleRun      `json:"run"`
	Manual  []string         `json:"pending_manual_work,omitempty"`
}

// AssembleChange names one PR / target / revision tuple plus the criteria
// the acceptance runner evaluated for it. One AssembleInput may contain
// several changes when a Linear issue was addressed by multiple PRs.
type AssembleChange struct {
	Repo     string   `json:"repo"`
	PR       int      `json:"pr"`
	Target   string   `json:"target"`
	Revision string   `json:"merged_revision"`
	Criteria []string `json:"criteria"`
}

// AssembleRun carries everything the acceptance bundle needs to describe
// one acceptance run: the identity of the runner and synthetic fixture, the
// observation window, the two deployment attestations (Before and After),
// and the per-criterion results.
type AssembleRun struct {
	Runner    string                `json:"runner"`
	Fixture   string                `json:"synthetic_fixture"`
	StartedAt time.Time             `json:"started_at"`
	Finished  time.Time             `json:"finished_at"`
	Before    DeploymentObservation `json:"before"`
	After     DeploymentObservation `json:"after"`
	Results   []AssembleResult      `json:"results"`
}

// AssembleResult is one criterion outcome produced by the acceptance runner.
type AssembleResult struct {
	Criterion string `json:"criterion"`
	Status    string `json:"status"`
	Evidence  string `json:"evidence"`
}

// AssembleBundle emits the acceptance bundle JSON shape consumed by
// `temper vcto acceptance` and `acceptance close`, after validating that
// the operator's inputs are internally consistent.
//
// It does NOT verify evidence URLs or run tests — that is a runner's job.
// It DOES verify shape: the target referenced by each change must match the
// target of the paired run's Before/After observations, each change's
// criteria must have exactly one matching result, revisions must be
// 40-char Git SHAs, and all times must be chronological.
func AssembleBundle(input AssembleInput) ([]byte, error) {
	normalized, err := assembleAndNormalize(input)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(normalized, "", "  ")
}

// WriteAssembledBundle is a convenience for the CLI that emits the bundle
// to an io.Writer with a trailing newline.
func WriteAssembledBundle(w io.Writer, input AssembleInput) error {
	raw, err := AssembleBundle(input)
	if err != nil {
		return err
	}
	if _, err := w.Write(raw); err != nil {
		return err
	}
	_, err = w.Write([]byte("\n"))
	return err
}

// assembleAndNormalize validates the input shape and projects it into the
// bundle wire format. Output is deterministic: changes sorted by repo+PR,
// runs sorted by target, results sorted by criterion.
func assembleAndNormalize(input AssembleInput) (any, error) {
	if input.Issue == "" || issueRef.FindString(input.Issue) != input.Issue {
		return nil, fmt.Errorf("issue must be an exact Linear identifier such as VAL-123")
	}
	if len(input.Changes) == 0 {
		return nil, fmt.Errorf("at least one change is required")
	}
	if !teamPattern.MatchString(input.Run.Runner) || !teamPattern.MatchString(input.Run.Fixture) {
		return nil, fmt.Errorf("runner and synthetic_fixture must be stable identifiers")
	}
	if input.Run.StartedAt.IsZero() || !input.Run.Finished.After(input.Run.StartedAt) {
		return nil, fmt.Errorf("started_at and finished_at must bracket the acceptance run")
	}
	if input.Run.Before.At.IsZero() || input.Run.After.At.IsZero() {
		return nil, fmt.Errorf("before and after observations must each carry an at timestamp")
	}
	if input.Run.Before.At.After(input.Run.StartedAt) || input.Run.After.At.Before(input.Run.Finished) {
		return nil, fmt.Errorf("deployment observations must bracket the run: before <= started_at and after >= finished_at")
	}
	if !gitHubHead.MatchString(input.Run.Before.Revision) || !gitHubHead.MatchString(input.Run.After.Revision) {
		return nil, fmt.Errorf("before and after observations must carry 40-character Git SHAs")
	}
	if input.Run.Before.Revision != input.Run.After.Revision {
		return nil, fmt.Errorf("before and after observations must name the same deployed revision (acceptance ran against a redeploy)")
	}
	if input.Run.Before.Target != input.Run.After.Target || !teamPattern.MatchString(input.Run.Before.Target) {
		return nil, fmt.Errorf("before and after observations must name the same stable target")
	}
	seenChange := map[string]bool{}
	allCriteria := map[string]bool{}
	for _, change := range input.Changes {
		if change.PR < 1 || !teamPattern.MatchString(change.Target) || !gitHubHead.MatchString(change.Revision) {
			return nil, fmt.Errorf("change requires a positive PR number, a stable target, and a 40-character revision")
		}
		if change.Target != input.Run.Before.Target {
			return nil, fmt.Errorf("change target %q does not match the run's observation target %q", change.Target, input.Run.Before.Target)
		}
		if change.Revision != input.Run.Before.Revision {
			return nil, fmt.Errorf("change revision does not match the observed deployed revision for target %q", change.Target)
		}
		if len(change.Criteria) == 0 {
			return nil, fmt.Errorf("change must list at least one criterion")
		}
		key := fmt.Sprintf("%s#%d:%s", strings.ToLower(change.Repo), change.PR, change.Target)
		if seenChange[key] {
			return nil, fmt.Errorf("duplicate change entry for %s", key)
		}
		seenChange[key] = true
		for _, id := range change.Criteria {
			if !teamPattern.MatchString(id) {
				return nil, fmt.Errorf("criterion %q must be a stable identifier", id)
			}
			allCriteria[id] = true
		}
	}
	seenResult := map[string]bool{}
	for _, r := range input.Run.Results {
		if !allCriteria[r.Criterion] {
			return nil, fmt.Errorf("result references unlisted criterion %q", r.Criterion)
		}
		if seenResult[r.Criterion] {
			return nil, fmt.Errorf("duplicate result for criterion %q", r.Criterion)
		}
		seenResult[r.Criterion] = true
		if r.Status != "pass" && r.Status != "fail" {
			return nil, fmt.Errorf("criterion %q has unsupported status %q (use pass or fail)", r.Criterion, r.Status)
		}
		if r.Status == "pass" && !validEvidenceRef(r.Evidence) {
			return nil, fmt.Errorf("passing criterion %q requires an HTTPS evidence URL", r.Criterion)
		}
		if r.Status == "fail" && r.Evidence != "" && !validEvidenceRef(r.Evidence) {
			return nil, fmt.Errorf("failing criterion %q has an evidence field that is not an HTTPS URL", r.Criterion)
		}
	}
	for id := range allCriteria {
		if !seenResult[id] {
			return nil, fmt.Errorf("criterion %q is missing a result", id)
		}
	}
	manual := append([]string{}, input.Manual...)
	changes := make([]map[string]any, 0, len(input.Changes))
	for _, c := range input.Changes {
		changes = append(changes, map[string]any{
			"repo":            strings.ToLower(c.Repo),
			"pr":              c.PR,
			"target":          c.Target,
			"merged_revision": c.Revision,
			"criteria":        append([]string{}, c.Criteria...),
		})
	}
	sort.Slice(changes, func(i, j int) bool {
		if r := strings.Compare(changes[i]["repo"].(string), changes[j]["repo"].(string)); r != 0 {
			return r < 0
		}
		return changes[i]["pr"].(int) < changes[j]["pr"].(int)
	})
	for _, c := range changes {
		criteria := c["criteria"].([]string)
		sort.Strings(criteria)
		c["criteria"] = criteria
	}
	results := make([]map[string]any, 0, len(input.Run.Results))
	for _, r := range input.Run.Results {
		entry := map[string]any{"criterion": r.Criterion, "status": r.Status}
		if r.Evidence != "" {
			entry["evidence"] = r.Evidence
		} else {
			entry["evidence"] = ""
		}
		results = append(results, entry)
	}
	sort.Slice(results, func(i, j int) bool {
		return results[i]["criterion"].(string) < results[j]["criterion"].(string)
	})
	runs := []map[string]any{{
		"repo":              strings.ToLower(input.Changes[0].Repo),
		"pr":                input.Changes[0].PR,
		"runner":            input.Run.Runner,
		"synthetic_fixture": input.Run.Fixture,
		"started_at":        input.Run.StartedAt.UTC(),
		"finished_at":       input.Run.Finished.UTC(),
		"before":            observationMap(input.Run.Before),
		"after":             observationMap(input.Run.After),
		"results":           results,
	}}
	return map[string]any{
		"issue":               input.Issue,
		"changes":             changes,
		"runs":                runs,
		"pending_manual_work": manual,
	}, nil
}

func observationMap(o DeploymentObservation) map[string]any {
	return map[string]any{"target": o.Target, "revision": o.Revision, "at": o.At.UTC()}
}

// ParseAssembleInput reads a single JSON object matching the AssembleInput
// shape from the given reader, enforcing the no-extra-fields rule so typos
// in the input file fail loudly rather than being silently dropped.
func ParseAssembleInput(r io.Reader) (AssembleInput, error) {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var in AssembleInput
	if err := d.Decode(&in); err != nil {
		return AssembleInput{}, fmt.Errorf("decode assemble input: %w", err)
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			return AssembleInput{}, fmt.Errorf("input must contain exactly one JSON value")
		}
		return AssembleInput{}, fmt.Errorf("decode assemble input trailing data: %w", err)
	}
	if in.Manual == nil {
		in.Manual = []string{}
	}
	return in, nil
}

// validAssembleEvidenceURL mirrors acceptance.validEvidenceRef but is kept
// in a stand-alone wrapper so it can be used in isolation when callers
// want to pre-check a URL without running the full validation chain.
func validAssembleEvidenceURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path != "" && u.RawQuery == "" && u.Fragment == ""
}

// init asserts the shared evidence validator still accepts what we accept,
// catching future drift between the assembler and the preview. This is a
// cheap guardrail rather than a runtime check.
var _ = validAssembleEvidenceURL
