package vcto

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
)

// AcceptanceReport summarizes a local evidence bundle without authorizing closure.
type AcceptanceReport struct {
	Issue            string   `json:"issue"`
	EvidenceComplete bool     `json:"evidence_complete"`
	Blockers         []string `json:"blockers"`
}

type acceptanceChange struct {
	Repo     string   `json:"repo"`
	PR       int      `json:"pr"`
	Target   string   `json:"target"`
	Revision string   `json:"merged_revision"`
	Criteria []string `json:"criteria"`
}

type deploymentObservation struct {
	Target   string    `json:"target"`
	Revision string    `json:"revision"`
	At       time.Time `json:"at"`
}

type acceptanceRun struct {
	Repo       string                `json:"repo"`
	PR         int                   `json:"pr"`
	Fixture    string                `json:"synthetic_fixture"`
	Runner     string                `json:"runner"`
	StartedAt  time.Time             `json:"started_at"`
	FinishedAt time.Time             `json:"finished_at"`
	Before     deploymentObservation `json:"before"`
	After      deploymentObservation `json:"after"`
	Results    []struct {
		Criterion string `json:"criterion"`
		Status    string `json:"status"`
		Evidence  string `json:"evidence"`
	} `json:"results"`
}

type acceptanceBundle struct {
	Issue   string             `json:"issue"`
	Changes []acceptanceChange `json:"changes"`
	Runs    []acceptanceRun    `json:"runs"`
	Manual  []string           `json:"pending_manual_work"`
}

type acceptanceKey struct {
	repo   string
	pr     int
	target string
}

const maxAcceptanceAge = 24 * time.Hour

// ReadAcceptancePreview validates bundle consistency only. It never fetches URLs,
// verifies who produced the bundle, executes tests, or changes Linear.
func ReadAcceptancePreview(r io.Reader, now time.Time) (AcceptanceReport, error) {
	return readAcceptancePreview(r, now, &acceptanceBundle{})
}

// Keep the validated inputs for closure without reopening a mutable file.
func readAcceptancePreview(r io.Reader, now time.Time, b *acceptanceBundle) (AcceptanceReport, error) {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(b); err != nil {
		return AcceptanceReport{}, fmt.Errorf("decode acceptance bundle: %w", err)
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		return AcceptanceReport{}, fmt.Errorf("expected exactly one JSON bundle")
	}
	if b.Issue == "" || issueRef.FindString(b.Issue) != b.Issue || len(b.Changes) == 0 || b.Runs == nil || b.Manual == nil {
		return AcceptanceReport{}, fmt.Errorf("bundle requires an exact issue identifier, at least one change, and explicit runs and pending_manual_work arrays")
	}
	out := AcceptanceReport{Issue: b.Issue, Blockers: []string{}}
	if len(b.Manual) > 0 {
		out.Blockers = append(out.Blockers, "manual work remains pending")
	}
	runs := make(map[acceptanceKey]acceptanceRun, len(b.Runs))
	for _, run := range b.Runs {
		key := acceptanceKey{strings.ToLower(run.Repo), run.PR, run.Before.Target}
		if _, exists := runs[key]; exists {
			return AcceptanceReport{}, fmt.Errorf("duplicate evidence for %s#%d / %s", key.repo, key.pr, key.target)
		}
		runs[key] = run
	}
	seen := make(map[acceptanceKey]bool, len(b.Changes))
	for _, change := range b.Changes {
		if _, err := Enroll([]string{change.Repo}, []string{"acceptance"}); err != nil {
			return AcceptanceReport{}, err
		}
		key := acceptanceKey{strings.ToLower(change.Repo), change.PR, change.Target}
		if change.PR < 1 || !teamPattern.MatchString(change.Target) || !gitHubHead.MatchString(change.Revision) || len(change.Criteria) == 0 || seen[key] {
			return AcceptanceReport{}, fmt.Errorf("invalid or duplicate required change %s#%d / %s", key.repo, key.pr, key.target)
		}
		seen[key] = true
		criteria := make(map[string]bool, len(change.Criteria))
		for _, id := range change.Criteria {
			if !teamPattern.MatchString(id) || criteria[id] {
				return AcceptanceReport{}, fmt.Errorf("invalid or duplicate criterion %q", id)
			}
			criteria[id] = true
		}
		prefix := fmt.Sprintf("%s#%d / %s: ", key.repo, key.pr, key.target)
		run, ok := runs[key]
		if !ok {
			out.Blockers = append(out.Blockers, prefix+"no acceptance run")
			continue
		}
		if run.Before.Revision != change.Revision || run.After.Revision != change.Revision || run.After.Target != change.Target {
			out.Blockers = append(out.Blockers, prefix+"observed deployment does not match the required revision and target")
		}
		if run.Before.At.IsZero() || run.StartedAt.IsZero() || !run.FinishedAt.After(run.StartedAt) || run.Before.At.After(run.StartedAt) || run.After.At.Before(run.FinishedAt) || run.After.At.After(now) {
			out.Blockers = append(out.Blockers, prefix+"deployment observations must bracket the test run and not be in the future")
		}
		if !run.Before.At.After(now.Add(-maxAcceptanceAge)) {
			out.Blockers = append(out.Blockers, prefix+"acceptance evidence is older than the 24-hour window")
		}
		if !teamPattern.MatchString(run.Fixture) || !teamPattern.MatchString(run.Runner) {
			out.Blockers = append(out.Blockers, prefix+"missing runner or synthetic fixture ID")
		}
		results := make(map[string]bool, len(run.Results))
		for _, result := range run.Results {
			if !criteria[result.Criterion] || results[result.Criterion] {
				return AcceptanceReport{}, fmt.Errorf("%sunexpected or duplicate result %q", prefix, result.Criterion)
			}
			results[result.Criterion] = true
			if result.Status != "pass" || !validEvidenceRef(result.Evidence) {
				out.Blockers = append(out.Blockers, prefix+result.Criterion+" has no passing result with an evidence link")
			}
		}
		for id := range criteria {
			if !results[id] {
				out.Blockers = append(out.Blockers, prefix+id+" is missing")
			}
		}
	}
	for k := range runs {
		if !seen[k] {
			return AcceptanceReport{}, fmt.Errorf("bundle contains an acceptance run for an unlisted change")
		}
	}
	slices.Sort(out.Blockers)
	out.EvidenceComplete = len(out.Blockers) == 0
	return out, nil
}

func validEvidenceRef(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path != "" && u.RawQuery == "" && u.Fragment == ""
}
