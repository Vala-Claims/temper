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

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/prsandbox"
	"github.com/Vala-Claims/temper/internal/run"
)

func TestPRDispatchRoundTrip(t *testing.T) {
	fx := newForegroundLaunchFixture(t, "omp", "spark", "omp", "omp", "spark/fixture")
	dir := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	sha, err := exec.Command(git, "-C", fx.dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSpace(string(sha))
	if err := os.WriteFile(filepath.Join(fx.dir, "review.go"), []byte("package review\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "review.go"}, {"-c", "user.name=Fixture", "-c", "user.email=test@example.test", "commit", "-m", "review"}, {"rev-parse", "HEAD"}} {
		sha, err = exec.Command(git, append([]string{"-C", fx.dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git: %v %s", err, sha)
		}
	}
	head := strings.TrimSpace(string(sha))
	t.Setenv("REAL_GIT", git)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	file := func(name, data string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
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
elif [ "$1 $2 $3 $4 $5" = 'quota status --json --max-age 600' ]; then
  exit 0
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
	path := file("state.json", `{"version":1,"repo":"demo/api","prs":{}}`)
	if err := pollPRs(t.Context(), "demo/api", path, &bytes.Buffer{}, activityFeed(t, fixture)); err != nil {
		t.Fatal(err)
	}
	inventory := file("workers.json", `{"workers":[{"id":"omp","identity":"other","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["review"],"hermes_quota_key":"omp","capacity":1,"health":"ready","observed_at":"`+now.Format(time.RFC3339)+`","valid_for_seconds":600}]}`)
	var warnings bytes.Buffer
	o := PRDispatchOptions{probe: fixturePRProbe, Config: config.Defaults(), Repo: "demo/api", State: path, Workers: inventory, Checkout: fx.dir, DB: filepath.Join(dir, "ledger.db"), Policy: PRPolicy{Repo: "demo/api", NotBefore: now, Routes: []string{"review"}, Builders: map[string]string{"dev": "worker"}, Models: map[string]string{"omp": "spark/fixture"}}, RefreshQuota: true, Stderr: &warnings}
	check := func(t *testing.T, want string) prDecision {
		t.Helper()
		var b bytes.Buffer
		err := DispatchPRJobs(t.Context(), o, &b)
		var d prDecision
		if err != nil || json.Unmarshal(b.Bytes(), &d) != nil || d.State != want {
			t.Fatalf("want %s, got %s, %v", want, b.String(), err)
		}
		return d
	}
	preview := check(t, "preview")
	if preview.Model != "spark/fixture" || preview.ReportPath != "" {
		t.Fatalf("unexpected preview fields: %+v", preview)
	}
	if warnings.Len() != 0 {
		t.Fatalf("unexpected quota warning: %s", warnings.String())
	}
	o.Apply = true
	t.Setenv("PR_FIXTURE", strings.ReplaceAll(live, head, strings.Repeat("b", 40)))
	check(t, "superseded")
	t.Setenv("PR_FIXTURE", strings.Replace(live, `"isCrossRepository":false`, `"isCrossRepository":true`, 1))
	check(t, "untrusted_source")
	t.Setenv("PR_FIXTURE", strings.Replace(live, `"login":"dev"`, `"login":"unknown"`, 1))
	check(t, "author_not_enrolled")
	t.Setenv("PR_FIXTURE", live)
	// A refused isolation probe must not consume a reservation or fall back.
	o.probe = nil
	var refused bytes.Buffer
	if err := DispatchPRJobs(t.Context(), o, &refused); err == nil || !strings.Contains(refused.String(), "PR isolation refused") {
		t.Fatalf("missing refusal: %s", refused.String())
	}
	o.probe = fixturePRProbe
	completed := check(t, "completed")
	if completed.Model != "spark/fixture" || completed.Launch == nil || completed.ReportPath == "" || !completed.ReportPresent {
		t.Fatalf("missing review outcome evidence: %+v", completed)
	}
	if completed.ReportStatus != "missing" || completed.AcceptedReportPath != "" {
		t.Fatal("Markdown alone counted as review evidence", completed)
	}
	check(t, "already_reserved")

	for _, tc := range []struct{ mode, want string }{
		{"clean", "no_findings"}, {"incremental", "findings"}, {"actionable", "findings"}, {"outside", "findings"},
		{"retry", "findings"}, {"moved", "invalid"}, {"unavailable", "invalid"}, {"unsafe", "invalid"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			o.DB = filepath.Join(t.TempDir(), "ledger.db")
			if tc.mode == "incremental" {
				data, err := os.ReadFile(path)
				var checkpoint prCheckpoint
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, &checkpoint); err != nil {
					t.Fatal(err)
				}
				j := PRJob{Action: "incremental", Head: head, Previous: base, Number: preview.Number, ObservedAt: now}
				j.ID = j.key(o.Repo)
				checkpoint.Jobs = []PRJob{j}
				data, err = json.Marshal(checkpoint)
				if err != nil {
					t.Fatal(err)
				}
				o.State = file("incremental.json", string(data))
				o.Policy.Routes = []string{"incremental"}
				defer func() { o.State, o.Policy.Routes = path, []string{"review"} }()
			}
			var id reviewIdentity
			o.probe = func(context.Context, string, string) (prWorker, error) {
				return func(_ context.Context, workspace, goal string, job prsandbox.Job) error {
					_, fields, ok := strings.Cut(goal, "Required report identity: ")
					if !ok || json.Unmarshal([]byte(fields), &id) != nil || id.RunID == "" || id.Head != head || id.Repo != o.Repo || id.PR != preview.Number || id.Version != 1 {
						t.Fatal("missing report identity", goal)
					}
					r := reviewReport{id, "no_findings", []reviewFinding{}}
					switch tc.mode {
					case "actionable", "incremental", "outside":
						r.Result = "findings"
						r.Findings = []reviewFinding{{"review.go", 1, "medium", "private evidence"}}
						if tc.mode == "outside" {
							r.Findings = append(r.Findings, reviewFinding{"review.go", 2, "high", "not in diff"})
						}
					case "retry":
						r.Result = "findings"
						if strings.Contains(goal, "REPAIR:") {
							r.Findings = []reviewFinding{{"review.go", 1, "high", "repaired location"}}
						} else {
							r.Findings = []reviewFinding{{"review.go", 2, "high", "not in diff"}}
						}
					case "moved":
						t.Setenv("PR_FIXTURE", strings.ReplaceAll(live, head, strings.Repeat("c", 40)))
					case "unavailable":
						t.Setenv("PR_FIXTURE", "{}")
					case "unsafe":
						return prsandbox.ErrReportRejected
					}
					data, err := json.Marshal(r)
					if err != nil {
						return err
					}
					return os.WriteFile(filepath.Join(workspace, "temper-pr-report.json"), data, 0600)
				}, nil
			}
			d := check(t, "completed")
			if d.ReportPresent || d.Launch == nil || d.Launch.RunID != id.RunID || d.ReportStatus != tc.want {
				t.Fatalf("wrong review outcome: %+v", d)
			}
			if tc.want == "invalid" {
				if d.ReportReason == "" || d.AcceptedReportPath != "" || d.FindingCount != nil {
					t.Fatal("invalid report advanced", d)
				}
			} else {
				reportRoot, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(o.DB), "reports"))
				if err != nil || filepath.Dir(d.AcceptedReportPath) != reportRoot || filepath.Ext(d.AcceptedReportPath) != ".json" || d.FindingCount == nil || *d.FindingCount != map[string]int{"findings": 1, "no_findings": 0}[tc.want] {
					t.Fatal("missing durable accepted report", d)
				}
			}
			if data, _ := json.Marshal(d); bytes.Contains(data, []byte("private evidence")) {
				t.Fatal("evidence leaked")
			}
			check(t, "already_reserved")
			if tc.mode == "actionable" || tc.mode == "incremental" {
				testPublishReview(t, o, d, base)
			}
		})
	}
}

func TestPRDispatchPinnedLaunch(t *testing.T) {
	fx := newForegroundLaunchFixture(t, "omp", "spark", "omp", "omp", "spark/fixture")
	git := func(args ...string) string {
		t.Helper()
		b, err := exec.Command("git", append([]string{"-C", fx.dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git: %v %s", err, b)
		}
		return strings.TrimSpace(string(b))
	}
	head := git("rev-parse", "HEAD")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-m", "different checkout HEAD")
	now := time.Now().UTC().Add(-time.Second)
	var quota DispatchQuota
	if err := json.Unmarshal([]byte(`{"providers":{"omp":{"windows":[{"used_percent":14}]}}}`), &quota.snapshot); err != nil {
		t.Fatal(err)
	}
	quota.snapshot.FetchedAt = now
	quota.snapshot.Providers["omp"].Windows[0].Reset = now.Add(time.Hour)
	w := WorkerStatus{ID: "omp", Identity: "reviewer", Agent: "omp", Provider: "spark", HermesQuotaKey: "omp", Repos: []string{"demo/api"}, Roles: []string{"review"}, Health: "ready", ObservedAt: now, ValidForSeconds: 600, Capacity: 1}
	input := dispatchInput{Request: DispatchRequest{Repo: "demo/api", Role: "review", Builder: "builder"}, Workers: []WorkerStatus{w}}
	launch := func() (LaunchResult, error) {
		return launchDispatch(t.Context(), fx.Ledger, config.Defaults(), input, quota, fx.dir, "pr-test", "omp", "spark/fixture", "fixture task", false, &prExecution{job: prsandbox.Job{Action: "review", Head: head}, probe: fixturePRProbe})
	}
	input.Request.Builder = "reviewer"
	if r, err := launch(); err != nil || r.Decision.Selected != nil {
		t.Fatal("allowed self review", r, err)
	}
	input.Request.Builder = "builder"
	r, err := launch()
	if err != nil || r.State != run.StateCompleted {
		t.Fatal(r, err)
	}
	mgr, err := run.Open(config.Defaults(), fx.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	stored, err := mgr.Store.GetRun(t.Context(), r.RunID)
	if err != nil || git("-C", stored.Workspace, "rev-parse", "HEAD") != head {
		t.Fatal("wrong worktree revision", err)
	}
	if replay, err := launch(); err != nil || replay.Decision.State != "already_reserved" {
		t.Fatal("replayed", replay, err)
	}
}

func TestPRDispatchMerge(t *testing.T) {
	for _, bad := range []string{"abc", "a/val-10-val-20", "x/ABC-12a"} {
		if linkedIssue(bad) != "" {
			t.Fatal(bad)
		}
	}
	id := linkedIssue("dev/val-123-fix")
	if id != "VAL-123" {
		t.Fatal(id)
	}
	caller := toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		if p.Name != "get_issue" || p.Arguments.(map[string]any)["id"] != id {
			t.Fatal(p)
		}
		return &mcp.CallToolResult{StructuredContent: map[string]any{"id": id, "statusType": "started"}}, nil
	})
	status, err := mergeStatus(t.Context(), caller, id)
	if err != nil || status != "needs_acceptance" {
		t.Fatal(status, err)
	}
}

func TestPRDispatchSparkFallback(t *testing.T) {
	now := time.Now()
	cfg := config.Defaults()
	w := WorkerStatus{ID: "omp", Identity: "spark-worker", Agent: "omp", Provider: "spark", HermesQuotaKey: "omp", Repos: []string{"demo/api"}, Roles: []string{"review"}, Health: "ready", ObservedAt: now, ValidForSeconds: 600, Capacity: 1}
	if checkSparkModel(w, "other/a") == nil || checkSparkModel(w, "spark/") == nil || checkSparkModel(w, "spark/model") != nil {
		t.Fatal("model gate")
	}
	pool, err := launchPool(dispatchInput{Workers: []WorkerStatus{w}}, DispatchQuota{}, w.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	remaining := 52
	paid := w
	paid.Agent = "codex"
	paid.ID = "codex"
	paid.Identity = "codex"
	paid.Provider = "openai"
	paid.HermesQuotaKey = "openai-codex"
	paid.Quotas = []QuotaWindow{{RemainingPercent: &remaining, ResetsAt: now.Add(time.Hour)}}
	p := prPool{eligible: append(pool, paid)}
	req := DispatchRequest{Repo: "demo/api", Role: "review", Builder: "author"}
	check := func(want string) {
		t.Helper()
		d, err := p.selectPRWorker(cfg, req, now)
		if err != nil || d.Selected == nil || d.Selected.Worker != want {
			t.Fatalf("want %s got %+v %v", want, d, err)
		}
	}
	check("codex")
	remaining = 0
	check("omp")
	p.pauses = []Pause{{Scope: PauseScopeFactory, Reason: "stop", Until: now.Add(time.Hour)}}
	if d, err := p.selectPRWorker(cfg, req, now); err != nil || d.Selected != nil {
		t.Fatal(d, err)
	}
}

func TestPRDispatchRankedPreference(t *testing.T) {
	now := time.Now()
	cfg := config.Defaults()
	mk := func(id string, headroom int) WorkerStatus {
		return WorkerStatus{ID: id, Identity: id + "-identity", Agent: "codex", Provider: "openai",
			Repos: []string{"demo/api"}, Roles: []string{"review"}, Health: "ready",
			ObservedAt: now, ValidForSeconds: 600, Capacity: 10,
			Quotas: []QuotaWindow{{RemainingPercent: &headroom, ResetsAt: now.Add(time.Hour)}}}
	}
	req := DispatchRequest{Repo: "demo/api", Role: "review", Builder: "author"}
	pool := &prPool{eligible: []WorkerStatus{mk("aaa", 90), mk("bbb", 50)}}

	// Without rankings the gated selector prefers the higher-headroom worker.
	d, err := pool.selectPRWorker(cfg, req, now)
	if err != nil || d.Selected == nil || d.Selected.Worker != "aaa" {
		t.Fatalf("gated pick = %+v %v", d, err)
	}

	// With rankings, the top-ranked eligible worker wins over headroom and
	// the decision explains why.
	pool.ranks = map[string]map[string]rankPreference{"review": {
		"aaa": {Rank: 3, Task: "review", Confidence: "high", Samples: 12},
		"bbb": {Rank: 1, Task: "review", Confidence: "medium", Samples: 5},
	}}
	d, err = pool.selectPRWorker(cfg, req, now)
	if err != nil || d.Selected == nil || d.Selected.Worker != "bbb" {
		t.Fatalf("ranked pick = %+v %v", d, err)
	}
	reason := ""
	for _, c := range d.Checks {
		if c.Worker == "bbb" && strings.Contains(c.Reason, "performance rank 1") {
			reason = c.Reason
		}
	}
	if reason == "" {
		t.Fatalf("missing rank explanation in checks: %+v", d.Checks)
	}

	// A ranked but ineligible worker is never resurrected.
	pool.eligible[1].quotaReason = "paused by operator"
	d, err = pool.selectPRWorker(cfg, req, now)
	if err != nil || d.Selected == nil || d.Selected.Worker != "aaa" {
		t.Fatalf("ineligible ranked worker picked: %+v %v", d, err)
	}
	for _, c := range d.Checks {
		if strings.Contains(c.Reason, "performance rank") {
			t.Fatalf("rank override leaked past eligibility: %+v", d.Checks)
		}
	}
}

func TestPRDispatchCapacityClaims(t *testing.T) {
	claims := []DispatchClaim{
		{Repo: "demo/api", Job: "pr-active", Held: true},
		{Repo: "demo/api", Job: "pr-done", Held: false},
		{Repo: "other/api", Job: "pr-other", Held: true},
		{Repo: "demo/api", Job: "build-job", Held: true},
	}
	if got := activePRClaims(claims, "demo/api"); got != 1 {
		t.Fatalf("active PR claims = %d", got)
	}
}

func TestPRDispatchPolicy(t *testing.T) {
	now := time.Now().UTC()
	opts := PRDispatchOptions{Repo: "demo/api", Apply: true}
	if opts.validate() == nil {
		t.Fatal("unscoped execution")
	}
	opts.Policy = PRPolicy{Repo: opts.Repo, Routes: []string{"review"}, NotBefore: now, Builders: map[string]string{"jc": "worker"}, Models: map[string]string{"agent": "model"}}
	if err := opts.validate(); err != nil {
		t.Fatal(err)
	}
	opts.Policy.Routes = []string{"merge"}
	if opts.validate() == nil {
		t.Fatal("unknown action")
	}
	opts.Policy.Routes = []string{"incremental"}
	if err := opts.validate(); err != nil {
		t.Fatal(err)
	}
	opts.Policy.Routes = []string{"classify"}
	if err := opts.validate(); err != nil {
		t.Fatal(err)
	}
	opts.Policy.Routes = []string{"remediate"}
	if err := opts.validate(); err != nil {
		t.Fatal(err)
	}
	opts.Policy.Routes = []string{"conflict"}
	if err := opts.validate(); err != nil {
		t.Fatal(err)
	}
	opts.Policy.Routes = []string{"reconcile"}
	if opts.validate() == nil {
		t.Fatal("apply policy authorized a remediation/reconcile route")
	}
	opts.Policy.Routes = []string{"review"}
	opts.Policy.Repo = "other/api"
	if opts.validate() == nil {
		t.Fatal("foreign policy")
	}
	job := PRJob{Action: "review", Number: 2, Head: strings.Repeat("a", 40), ObservedAt: now}
	if job.current(prSnapshot{State: "OPEN", Head: strings.Repeat("b", 40)}, now) {
		t.Fatal("stale head")
	}
}
