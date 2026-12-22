package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/prsandbox"
)

// TestPRDispatchRecheck covers the recheck slice: an incremental push with
// prior accepted findings becomes an independent re-review that records each
// prior finding as resolved, unresolved, regressed or unverifiable, with
// stale-evidence recovery, self-review exclusion, bounded cycles and replay.
func TestPRDispatchRecheck(t *testing.T) {
	fx := newForegroundLaunchFixture(t, "omp", "spark", "omp", "omp", "spark/fixture")
	dir := t.TempDir()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(gitBin, append([]string{"-C", fx.dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("-c", "user.name=F", "-c", "user.email=f@t.test", "commit", "--allow-empty", "-q", "-m", "init")
	base := runGit("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(fx.dir, "target.txt"), []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "target.txt")
	runGit("-c", "user.name=F", "-c", "user.email=f@t.test", "commit", "-q", "-m", "previous")
	previous := runGit("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(fx.dir, "target.txt"), []byte("fixed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "target.txt")
	runGit("-c", "user.name=F", "-c", "user.email=f@t.test", "commit", "-q", "-m", "head")
	head := runGit("rev-parse", "HEAD")
	t.Setenv("REAL_GIT", gitBin)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	file := func(name, data string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file("git", `#!/bin/sh
if [ "$3" = fetch ]; then exit 0; fi
exec "$REAL_GIT" "$@"
`)
	file("gh", `#!/bin/sh
[ "$1 $2" = 'api graphql' ] || exit 1
printf '%s\n' "$PR_FIXTURE"
`)
	file("hermes", `#!/bin/sh
if [ "$1 $2 $3 $4" = 'quota status --cached --json' ]; then
  printf '%s\n' "$QUOTA_FIXTURE"
else
  exit 1
fi
`)
	now := time.Now().UTC().Add(-time.Second)
	t.Setenv("QUOTA_FIXTURE", `{"fetched_at":"`+now.Format(time.RFC3339)+`","providers":{"omp":{"windows":[{"used_percent":15,"reset_at":"`+now.Add(time.Hour).Format(time.RFC3339)+`"}]}}}`)
	fixture := strings.NewReplacer("acme/demo", "demo/api", strings.Repeat("a", 40), head).Replace(activityFixture)
	node := strings.TrimSuffix(strings.SplitN(fixture, `"nodes":[`, 2)[1], `]}}}}`)
	live := `{"data":{"repository":{"nameWithOwner":"demo/api","pullRequest":{"author":{"login":"dev"},"baseRefOid":"` + base + `","isCrossRepository":false,` + node[1:] + `}}}`
	t.Setenv("PR_FIXTURE", live)
	inventory := file("workers.json", `{"workers":[{"id":"omp","identity":"independent","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["review"],"hermes_quota_key":"omp","capacity":1,"health":"ready","observed_at":"`+now.Format(time.RFC3339)+`","valid_for_seconds":600}]}`)
	snapshot := prSnapshot{State: "OPEN", Head: head, Items: map[string]activityValue{"draft": {State: "false"}}}
	priorReport := func() reviewReport {
		id := reviewIdentity{Version: 1, Repo: "demo/api", PR: 3, Head: previous, RunID: "review-1"}
		return reviewReport{id, "findings", []reviewFinding{
			{Path: "target.txt", Line: 1, Severity: "high", Evidence: "bad line"},
			{Path: "target.txt", Line: 1, Severity: "low", Evidence: "style issue"},
		}}
	}
	// The probe acts as the recheck (or plain incremental) worker.
	worker := func(mode string) prProbe {
		return func(context.Context, string, string) (prWorker, error) {
			return func(_ context.Context, workspace, goal string, job prsandbox.Job) error {
				if mode == "full" {
					if job.Action != "review" || job.Previous != "" || job.Head != head || job.Base != base || !strings.Contains(goal, prGoals["review"]) {
						return os.ErrInvalid
					}
					if _, err := os.Stat(filepath.Join(workspace, prFindingsFileName)); !os.IsNotExist(err) {
						return os.ErrInvalid
					}
				} else if job.Action != "incremental" {
					t.Fatal("sandbox job must stay incremental", job.Action)
				}
				_, fields, ok := strings.Cut(goal, "Required report identity: ")
				var id reviewIdentity
				if !ok || json.Unmarshal([]byte(fields), &id) != nil || id.RunID == "" {
					t.Fatal("missing report identity", goal)
				}
				if mode == "review" || mode == "full" {
					r := reviewReport{id, "no_findings", []reviewFinding{}}
					if mode == "full" {
						r.Result, r.Findings = "findings", priorReport().Findings[:1]
					}
					out, err := json.Marshal(r)
					if err != nil {
						return err
					}
					return os.WriteFile(filepath.Join(workspace, "temper-pr-report.json"), out, 0o600)
				}
				if !strings.Contains(goal, "prior actionable findings") {
					t.Fatal("goal is not the recheck task")
				}
				data, err := os.ReadFile(filepath.Join(workspace, prFindingsFileName))
				if err != nil {
					return err
				}
				var in prFindingsFile
				if json.Unmarshal(data, &in) != nil || in.SchemaVersion != 1 || in.Head != head || in.Previous != previous || len(in.Findings) == 0 {
					return os.ErrInvalid
				}
				report := map[string]any{"version": 1, "repo": id.Repo, "pr": id.PR, "head": id.Head,
					"run_id": id.RunID, "result": "no_findings", "findings": []any{}, "resolutions": []any{}}
				res := func(status ...string) []any {
					out := []any{}
					for i, f := range in.Findings {
						s := "resolved"
						if i < len(status) {
							s = status[i]
						}
						out = append(out, map[string]any{"finding_id": f.FindingID, "status": s, "evidence": "diff shows it"})
					}
					return out
				}
				switch mode {
				case "partial":
					report["result"] = "findings"
					report["findings"] = []any{map[string]any{"path": "target.txt", "line": 1, "severity": "low", "evidence": "new nit"}}
					report["resolutions"] = res("resolved", "unresolved")
				case "regressed":
					report["resolutions"] = res("regressed", "unverifiable")
				case "unknown-id":
					report["resolutions"] = []any{map[string]any{"finding_id": "not-a-prior-finding", "status": "resolved", "evidence": "x"}}
				case "bad-status":
					report["resolutions"] = res("maybe")
				default:
					report["resolutions"] = res()
				}
				out, err := json.Marshal(report)
				if err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(workspace, "temper-pr-report.json"), out, 0o600)
			}, nil
		}
	}
	newOptions := func(name, mode string) PRDispatchOptions {
		t.Helper()
		db := filepath.Join(dir, "ledger-"+name+".db")
		l, err := OpenLedger(context.Background(), db)
		if err != nil {
			t.Fatal(err)
		}
		reportPath := file("prior-"+name+".json", string(mustMarshalRecheck(t, priorReport())))
		if err := l.admitReview(context.Background(), priorReport(), reportPath, base, "dev", "independent"); err != nil {
			t.Fatal(err)
		}
		l.Close()
		j := PRJob{Action: "incremental", Head: head, Previous: previous, Number: 3, ObservedAt: now}
		j.ID = j.key("demo/api")
		checkpoint := file("state-"+name+".json", string(mustMarshalRecheck(t, prCheckpoint{
			Version: 1, Repo: "demo/api",
			PRs:  map[int]prSnapshot{3: snapshot},
			Jobs: []PRJob{j},
		})))
		return PRDispatchOptions{probe: worker(mode), Config: config.Defaults(), Repo: "demo/api", State: checkpoint,
			Workers: inventory, Checkout: fx.dir, DB: db, Policy: PRPolicy{Repo: "demo/api", NotBefore: now,
				Routes: []string{"incremental"}, Builders: map[string]string{"dev": "worker"}, Models: map[string]string{"omp": "spark/fixture"}}}
	}
	dispatch := func(o PRDispatchOptions, apply bool) prDecision {
		t.Helper()
		o.Apply = apply
		var out bytes.Buffer
		if err := DispatchPRJobs(t.Context(), o, &out); err != nil {
			t.Fatalf("dispatch err=%v out=%s", err, out.String())
		}
		var d prDecision
		if err := json.Unmarshal(out.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}

	// No prior findings: plain incremental behavior, unchanged.
	plain := newOptions("plain", "review")
	if err := os.Remove(plain.DB); err != nil {
		t.Fatal(err)
	}
	if plainDone := dispatch(plain, true); plainDone.Action != "incremental" || plainDone.ReportStatus != "no_findings" || plainDone.Resolutions != nil {
		t.Fatalf("plain incremental changed: %+v", plainDone)
	}

	// Fixed: every prior finding resolved, nothing new.
	fixedOpts := newOptions("fixed", "fixed")
	fixedOpts.Policy.Routes = []string{"incremental", "review"}
	fixed := dispatch(fixedOpts, true)
	if fixed.Action != "recheck" || fixed.ReportStatus != "rechecked" || len(fixed.Resolutions) != 2 ||
		fixed.Resolutions[0].Status != "resolved" || fixed.Resolutions[1].Status != "resolved" ||
		fixed.FindingCount == nil || *fixed.FindingCount != 0 {
		t.Fatalf("fixed: %+v", fixed)
	}
	// Replay (also simulating a controller restart: the ledger is the state)
	// never dispatches the same job twice.
	if replay := dispatch(fixedOpts, true); replay.State != "already_reserved" {
		t.Fatalf("replay: %+v", replay)
	}

	// Partially fixed: one resolved, one unresolved, plus a new finding.
	partial := dispatch(newOptions("partial", "partial"), true)
	if partial.ReportStatus != "rechecked" || len(partial.Resolutions) != 2 || partial.Resolutions[1].Status != "unresolved" ||
		partial.FindingCount == nil || *partial.FindingCount != 1 || len(partial.FindingIDs) != 1 || partial.State != "completed" {
		t.Fatalf("partial: %+v", partial)
	}

	// Regressed / unverifiable statuses are recorded verbatim.
	if regressed := dispatch(newOptions("regressed", "regressed"), true); len(regressed.Resolutions) != 2 ||
		regressed.Resolutions[0].Status != "regressed" || regressed.Resolutions[1].Status != "unverifiable" {
		t.Fatalf("regressed: %+v", regressed.Resolutions)
	}

	// Contract violations: unknown finding and invented statuses are invalid.
	for _, mode := range []string{"unknown-id", "bad-status"} {
		if d := dispatch(newOptions(mode, mode), true); d.ReportStatus != "invalid" {
			t.Fatalf("%s accepted: %+v", mode, d)
		}
	}

	// A skipped push leaves the findings two heads behind. An
	// incremental-only policy still cannot authorize a full review.
	stale := newOptions("stale", "full")
	l, err := OpenLedger(context.Background(), stale.DB)
	if err != nil {
		t.Fatal(err)
	}
	wrongHead := priorReport()
	wrongHead.Head = base
	wrongHead.RunID = "review-2"
	reportPath := file("skipped-head.json", string(mustMarshalRecheck(t, wrongHead)))
	if err := l.admitReview(context.Background(), wrongHead, reportPath, base, "dev", "independent"); err != nil {
		t.Fatal(err)
	}
	l.Close()
	if d := dispatch(stale, true); d.State != "needs_input" || !strings.Contains(d.Reason, "stale") {
		t.Fatalf("stale evidence dispatched: %+v", d)
	}

	stale.Policy.Routes = []string{"incremental", "review"}
	full := PRJob{Number: 3, Action: "review", Head: head, ObservedAt: now}
	full.ID = full.key(stale.Repo)
	if d := dispatch(stale, false); d.State != "preview" || d.Action != "review" || d.Job != full.ID {
		t.Fatalf("missing fresh review preview: %+v", d)
	}
	t.Setenv("PR_FIXTURE", strings.ReplaceAll(live, head, strings.Repeat("c", 40)))
	if d := dispatch(stale, true); d.State != "superseded" || d.Launch != nil {
		t.Fatalf("review launched after head moved: %+v", d)
	}
	t.Setenv("PR_FIXTURE", live)
	pinned := stale
	pinned.Job = full.ID
	fresh := dispatch(pinned, true)
	if fresh.Action != "review" || fresh.Job != full.ID || fresh.ReportStatus != "findings" || fresh.AcceptedReportPath == "" {
		t.Fatalf("fresh review not accepted: %+v", fresh)
	}
	if replay := dispatch(stale, true); replay.State != "already_reserved" || replay.Job != full.ID || replay.Launch != nil {
		t.Fatalf("stale replay launched again: %+v", replay)
	}

	// Backfill an open PR without a review job. Don't use dispatch time
	// to revive a pre-policy observation.
	bare := newOptions("bare", "full")
	bare.Policy.Routes = []string{"review"}
	bare.State = file("bare.json", string(mustMarshalRecheck(t, prCheckpoint{
		Version: 1, Repo: bare.Repo, LastChange: now, PRs: map[int]prSnapshot{3: snapshot},
	})))
	tooOld := bare
	tooOld.Policy.NotBefore = now.Add(time.Second)
	if d := dispatch(tooOld, false); d.State != "idle" {
		t.Fatalf("revived pre-policy checkpoint: %+v", d)
	}
	if d := dispatch(bare, true); d.Job != full.ID || d.ReportStatus != "findings" {
		t.Fatalf("uncovered open PR: %+v", d)
	}
	covered := newOptions("covered", "full")
	covered.State, covered.Policy.Routes = bare.State, bare.Policy.Routes
	l, err = OpenLedger(t.Context(), covered.DB)
	if err != nil {
		t.Fatal(err)
	}
	current := priorReport()
	current.Head, current.RunID = head, "already-reviewed"
	if err := l.admitReview(t.Context(), current, file("current.json", string(mustMarshalRecheck(t, current))), base, "dev", "independent"); err != nil {
		t.Fatal(err)
	}
	l.Close()
	if d := dispatch(covered, true); d.Launch != nil || d.State != "idle" {
		t.Fatalf("accepted current head reviewed twice: %+v", d)
	}

	// Moved head: the live PR head no longer matches the job.
	moved := newOptions("moved", "fixed")
	t.Setenv("PR_FIXTURE", strings.ReplaceAll(live, head, strings.Repeat("c", 40)))
	if d := dispatch(moved, true); d.State != "superseded" {
		t.Fatalf("moved head dispatched: %+v", d)
	}
	t.Setenv("PR_FIXTURE", live)

	// Self-review prevention: the last fixer must not recheck their own fix.
	excluded := newOptions("excluded", "partial")
	l, err = OpenLedger(context.Background(), excluded.DB)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.writePRCycle(context.Background(), prCycleRecord{Repo: "demo/api", PR: 3, Cycle: 1, Fixer: "independent", LastRun: "r", LastHead: head}); err != nil {
		t.Fatal(err)
	}
	l.Close()
	if d := dispatch(excluded, false); d.State != "queued" {
		t.Fatalf("fixer selected as recheck reviewer: %+v", d)
	}

	excluded.State, excluded.Policy.Routes = bare.State, bare.Policy.Routes
	if d := dispatch(excluded, false); d.Action != "review" || d.State != "queued" {
		t.Fatalf("fixer selected for recovery review: %+v", d)
	}

	// Bounded cycles: at the limit, unresolved findings escalate and pause
	// further remediation until the operator resets.
	atLimit := newOptions("limit", "partial")
	atLimit.Policy.Remediation = &RemediationPolicy{Job: "pr-x", ReviewRun: "rr", FindingID: "f", Verify: "true"}
	atLimit.Policy.Routes = []string{"incremental", "remediate"}
	src := map[string]activityValue{"review:V": {State: "CHANGES_REQUESTED"}, "decision": {State: "CHANGES_REQUESTED"}}
	carrying := prSnapshot{State: "OPEN", Head: head, Items: map[string]activityValue{
		"draft": {State: "false"}, "review:V": {State: "CHANGES_REQUESTED"}, "decision": {State: "CHANGES_REQUESTED"}}}
	remediationJob := PRJob{ID: "pr-x", Action: "remediate", Number: 3, Head: head, Sources: src, ObservedAt: now}
	target := prTarget{activityPR: activityPR{Number: 3}, BaseRefOID: base}
	target.Author.Login = "dev"
	stale.Policy.Remediation = &RemediationPolicy{Mode: "auto"}
	l, err = OpenLedger(t.Context(), stale.DB)
	if err != nil {
		t.Fatal(err)
	}
	evidence, _, err := l.selectRemediation(t.Context(), stale, remediationJob, target, carrying)
	l.Close()
	if err != nil || evidence == nil || evidence.ReviewRun != fresh.Launch.RunID {
		t.Fatalf("remediation did not bind fresh review: %+v %v", evidence, err)
	}
	l, err = OpenLedger(context.Background(), atLimit.DB)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.writePRCycle(context.Background(), prCycleRecord{Repo: "demo/api", PR: 3, Cycle: 3, Fixer: "other", LastRun: "r", LastHead: previous}); err != nil {
		t.Fatal(err)
	}
	l.Close()
	escalated := dispatch(atLimit, true)
	if escalated.State != "escalated" || !strings.Contains(escalated.Reason, "unresolved") || escalated.ReportStatus != "rechecked" {
		t.Fatalf("escalation: %+v", escalated)
	}
	// The pause blocks further remediation bindings for this PR.
	l, err = OpenLedger(context.Background(), atLimit.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.selectRemediation(context.Background(), atLimit, remediationJob, target, carrying); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("escalated PR still remediates: %v", err)
	}
	l.Close()
	// Operator reset clears the pause; the next refusal is about evidence,
	// not the pause.
	if _, err := PRCycleStatus(context.Background(), "demo/api", 3, atLimit.DB, true); err != nil {
		t.Fatal(err)
	}
	l, err = OpenLedger(context.Background(), atLimit.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, _, err := l.selectRemediation(context.Background(), atLimit, remediationJob, target, carrying); err == nil || strings.Contains(err.Error(), "paused") {
		t.Fatalf("remediation still paused after reset: %v", err)
	}
}

func mustMarshalRecheck(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
