package vcto

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// AcceptanceResults is the per-criterion outcome of one acceptance run,
// keyed by test identifier. It is the bridge between whatever test runner
// the operator already uses and `temper vcto acceptance assemble`.
type AcceptanceResults struct {
	Runner    string           `json:"runner"`
	Fixture   string           `json:"synthetic_fixture"`
	Evidence  string           `json:"evidence_url"`
	StartedAt string           `json:"started_at"`
	Finished  string           `json:"finished_at"`
	Results   []AssembleResult `json:"results"`
}

// ReadAcceptanceResults parses a test-runner report and normalizes it into
// the per-criterion results consumed by `assemble`. The reader accepts:
//
//   - the Temper-native shape: {"runner":…,"synthetic_fixture":…,"results":[…]}
//   - a Playwright JSON reporter file: top-level {"suites":[{"specs":[…]}]}
//     with each spec's expected/unexpected status mapped to pass / fail
//
// Anything else is rejected rather than guessed, so an unrecognized runner
// cannot silently produce a vacuous all-pass bundle.
func ReadAcceptanceResults(r io.Reader) (AcceptanceResults, error) {
	d := json.NewDecoder(r)
	d.UseNumber()
	var raw map[string]any
	if err := d.Decode(&raw); err != nil {
		return AcceptanceResults{}, fmt.Errorf("decode acceptance results: %w", err)
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			return AcceptanceResults{}, fmt.Errorf("results must contain exactly one JSON value")
		}
		return AcceptanceResults{}, fmt.Errorf("decode acceptance results trailing data: %w", err)
	}
	if _, ok := raw["results"]; ok {
		return decodeNativeResults(raw)
	}
	return decodePlaywrightResults(raw)
}

// decodeNativeResults accepts the exact shape Temper itself emits.
func decodeNativeResults(raw map[string]any) (AcceptanceResults, error) {
	var out struct {
		Runner   string           `json:"runner"`
		Fixture  string           `json:"synthetic_fixture"`
		Evidence string           `json:"evidence_url"`
		Results  []AssembleResult `json:"results"`
	}
	if err := remarshal(raw, &out); err != nil {
		return AcceptanceResults{}, err
	}
	if out.Runner == "" || out.Fixture == "" {
		return AcceptanceResults{}, fmt.Errorf("results require runner and synthetic_fixture")
	}
	seen := map[string]bool{}
	for _, res := range out.Results {
		if res.Criterion == "" || seen[res.Criterion] {
			return AcceptanceResults{}, fmt.Errorf("duplicate or empty criterion %q", res.Criterion)
		}
		seen[res.Criterion] = true
		if res.Status != "pass" && res.Status != "fail" {
			return AcceptanceResults{}, fmt.Errorf("criterion %q has unsupported status %q", res.Criterion, res.Status)
		}
	}
	return AcceptanceResults{Runner: out.Runner, Fixture: out.Fixture, Evidence: out.Evidence, Results: out.Results}, nil
}

// playwrightSpec mirrors the subset of Playwright's JSON reporter we read.
type playwrightSpec struct {
	Title string `json:"title"`
	OK    *bool  `json:"ok"`
	Tests []struct {
		Status string `json:"status"` // passed | failed | timedOut | skipped
	} `json:"tests"`
}

type playwrightSuite struct {
	Suites []playwrightSuite `json:"suites"`
	Specs  []playwrightSpec  `json:"specs"`
}

type playwrightReport struct {
	Suites []playwrightSuite `json:"suites"`
	Stats  *struct {
		StartTime string `json:"startTime"`
		EndTime   string `json:"endTime"`
	} `json:"stats"`
}

// decodePlaywrightResults maps a Playwright JSON reporter file into
// criterion/status entries. Spec titles become criterion IDs; `skipped`
// tests are rejected (an unrun acceptance test cannot be silently dropped)
// while `timedOut` counts as a failure.
func decodePlaywrightResults(raw map[string]any) (AcceptanceResults, error) {
	var report playwrightReport
	if err := remarshal(raw, &report); err != nil {
		return AcceptanceResults{}, err
	}
	if len(report.Suites) == 0 {
		return AcceptanceResults{}, fmt.Errorf("results are neither Temper-native nor a Playwright JSON report with suites")
	}
	var specs []playwrightSpec
	var walk func([]playwrightSuite)
	walk = func(suites []playwrightSuite) {
		for _, s := range suites {
			specs = append(specs, s.Specs...)
			walk(s.Suites)
		}
	}
	walk(report.Suites)
	if len(specs) == 0 {
		return AcceptanceResults{}, fmt.Errorf("Playwright report contains no test specs")
	}
	seen := map[string]bool{}
	out := AcceptanceResults{}
	for _, spec := range specs {
		title := strings.TrimSpace(spec.Title)
		if title == "" {
			return AcceptanceResults{}, fmt.Errorf("test with empty title cannot be used as a criterion")
		}
		// Test titles are prose; criterion IDs are stable identifiers
		// (assemble requires ^[A-Za-z0-9_-]+$). Normalize whitespace runs
		// to dashes so the downstream bundle is valid without silently
		// dropping information.
		criterion := normalizeCriterionID(title)
		if seen[criterion] {
			return AcceptanceResults{}, fmt.Errorf("test titles normalize to duplicate criterion %q", criterion)
		}
		seen[criterion] = true
		if len(spec.Tests) == 0 {
			return AcceptanceResults{}, fmt.Errorf("test %q has no result entries", title)
		}
		status := ""
		for _, t := range spec.Tests {
			switch t.Status {
			case "passed":
				status = "pass"
			case "failed", "timedOut":
				status = "fail"
			case "skipped":
				return AcceptanceResults{}, fmt.Errorf("test %q was skipped; acceptance evidence requires every criterion to run", title)
			default:
				return AcceptanceResults{}, fmt.Errorf("test %q has unsupported status %q", title, t.Status)
			}
		}
		out.Results = append(out.Results, AssembleResult{Criterion: criterion, Status: status})
	}
	if report.Stats != nil {
		out.StartedAt = report.Stats.StartTime
		out.Finished = report.Stats.EndTime
	}
	return out, nil
}

// normalizeCriterionID converts a prose test title into the stable
// identifier form `assemble` accepts: whitespace runs collapse to a
// single dash, characters outside [A-Za-z0-9_-] are dropped, and the
// result is lowercased so two titles that differ only in case or spacing
// cannot produce two different criteria for the same test.
func normalizeCriterionID(title string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
			prevDash = false
		case r == '-':
			if !prevDash && b.Len() > 0 {
				b.WriteRune('-')
				prevDash = true
			}
		default:
			if !prevDash && b.Len() > 0 {
				b.WriteRune('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// ParseAcceptanceResults reads a results file from disk.
func ParseAcceptanceResults(path string) (AcceptanceResults, error) {
	f, err := os.Open(path)
	if err != nil {
		return AcceptanceResults{}, fmt.Errorf("open acceptance results: %w", err)
	}
	defer f.Close()
	return ReadAcceptanceResults(f)
}

func remarshal(raw map[string]any, dest any) error {
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, dest); err != nil {
		return fmt.Errorf("decode acceptance results: %w", err)
	}
	return nil
}
