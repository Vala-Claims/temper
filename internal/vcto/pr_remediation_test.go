package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/prsandbox"
)

func TestVerifyRemediationWorktreeOutcomes(t *testing.T) {
	repo := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run(repo, "init", "-b", "main")
	run(repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "target.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", "target.txt")
	run(repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-m", "target")
	head := run(repo, "rev-parse", "HEAD")
	wt := t.TempDir()
	os.Remove(wt)
	run(repo, "worktree", "add", "-b", "temper/test", wt, head)
	baseBefore, err := worktreeStatus(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "target.txt"), []byte("fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "temper-pr-report.md"), []byte("report\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outcome, changed, reason, err := verifyRemediationWorktree(context.Background(), repo, wt, head, baseBefore)
	if err != nil || outcome != "completed" || len(changed) != 1 || changed[0] != "target.txt" || reason != "" {
		t.Fatalf("outcome=%s changed=%v reason=%q err=%v", outcome, changed, reason, err)
	}
	if err := os.Remove(filepath.Join(wt, "temper-pr-report.md")); err != nil {
		t.Fatal(err)
	}
	outcome, _, _, err = verifyRemediationWorktree(context.Background(), repo, wt, head, baseBefore)
	if err != nil || outcome != "needs_input" {
		t.Fatalf("missing report outcome=%s err=%v", outcome, err)
	}
	run(wt, "add", "target.txt")
	run(wt, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-m", "not allowed")
	outcome, _, _, err = verifyRemediationWorktree(context.Background(), repo, wt, head, baseBefore)
	if err != nil || outcome != "failed" {
		t.Fatalf("head change outcome=%s err=%v", outcome, err)
	}
}

func TestPRDispatchRemediate(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(fx.dir, "target.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "target.txt")
	runGit("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-m", "target")
	head := runGit("rev-parse", "HEAD")
	baseSHA := runGit("rev-parse", "HEAD^")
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
	file("git", "#!/bin/sh\nif [ \"$3\" = fetch ]; then exit 0; fi\nexec \"$REAL_GIT\" \"$@\"\n")
	file("gh", `#!/bin/sh
case "$*" in
  *"nodes(ids:"*) printf '%s\n' '{"data":{"nodes":[{"__typename":"PullRequestReview","id":"V","updatedAt":"2026-12-17T06:00:00Z","state":"CHANGES_REQUESTED","body":"Fix target"}]}}' ;;
  *"api graphql"*) printf '%s\n' "$PR_FIXTURE" ;;
  *) exit 1 ;;
esac
`)
	file("hermes", "#!/bin/sh\n[ \"$1 $2 $3 $4\" = 'quota status --cached --json' ] || exit 1\nprintf '%s\\n' \"$QUOTA_FIXTURE\"\n")
	now := time.Now().UTC().Add(-time.Second)
	t.Setenv("QUOTA_FIXTURE", `{"fetched_at":"`+now.Format(time.RFC3339)+`","providers":{"omp":{"windows":[{"used_percent":15,"reset_at":"`+now.Add(time.Hour).Format(time.RFC3339)+`"}]}}}`)
	fixture := strings.NewReplacer("acme/demo", "demo/api", strings.Repeat("a", 40), head, `"APPROVED"`, `"CHANGES_REQUESTED"`).Replace(activityFixture)
	node := strings.TrimSuffix(strings.SplitN(fixture, `"nodes":[`, 2)[1], `]}}}}`)
	live := `{"data":{"repository":{"nameWithOwner":"demo/api","pullRequest":{"author":{"login":"dev"},"baseRefOid":"` + baseSHA + `","isCrossRepository":false,` + node[1:] + `}}}`
	t.Setenv("PR_FIXTURE", live)
	path := file("state.json", `{"version":1,"repo":"demo/api","prs":{}}`)
	if err := pollPRs(t.Context(), "demo/api", path, &bytes.Buffer{}, activityFeed(t, fixture)); err != nil {
		t.Fatal(err)
	}
	inventory := file("workers.json", `{"workers":[{"id":"omp","identity":"other","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["build"],"hermes_quota_key":"omp","capacity":1,"health":"ready","observed_at":"`+now.Format(time.RFC3339)+`","valid_for_seconds":600}]}`)
	o := PRDispatchOptions{probe: fixturePRProbe, Config: config.Defaults(), Repo: "demo/api", State: path, Workers: inventory, Checkout: fx.dir, DB: filepath.Join(dir, "ledger.db"), Policy: PRPolicy{Repo: "demo/api", NotBefore: now, Routes: []string{"remediate"}, Builders: map[string]string{"dev": "worker"}, Models: map[string]string{"omp": "spark/fixture"}}}
	run := func(apply bool) prDecision {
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
	unbound := run(true)
	if unbound.State != "needs_input" || unbound.Launch != nil {
		t.Fatalf("launched without a finding: %+v", unbound)
	}
	id := reviewIdentity{Version: 1, Repo: o.Repo, PR: unbound.Number, Head: head, RunID: "review-1"}
	finding := reviewFinding{Path: "target.txt", Line: 1, Severity: "high", Evidence: "Fix target"}
	report := reviewReport{id, "findings", []reviewFinding{finding}}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	reportPath := file("admitted.json", string(data))
	ledger, err := OpenLedger(t.Context(), o.DB)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.admitReview(t.Context(), report, reportPath, baseSHA, "dev", "independent"); err != nil {
		t.Fatal(err)
	}
	ledger.Close()
	rule := &RemediationPolicy{Job: unbound.Job, ReviewRun: id.RunID, FindingID: newInlineComment(id, finding).FindingID, Verify: "grep -Fxq fixed target.txt"}
	o.Policy.Remediation = rule
	verified := 0
	o.verify = func(ctx context.Context, path, script string) (string, error) {
		verified++
		b, err := os.ReadFile(filepath.Join(path, "target.txt"))
		if err != nil || string(b) != "fixed\n" || script != rule.Verify {
			t.Fatal("wrong verification input")
		}
		return "one test passed", nil
	}
	saved := rule.FindingID
	rule.FindingID = "unrelated"
	if d := run(true); d.State != "needs_input" || d.Launch != nil {
		t.Fatal("untrusted finding accepted", d)
	}
	rule.FindingID = saved
	file("workers.json", strings.Replace(string(mustReadRemediation(t, inventory)), `"other"`, `"independent"`, 1))
	if d := run(true); d.State != "queued" || d.Launch != nil {
		t.Fatal("reviewer selected as fixer", d)
	}
	file("workers.json", strings.Replace(string(mustReadRemediation(t, inventory)), `"independent"`, `"other"`, 1))
	// Every rejected case still launches a worker and takes a claim, so run
	// each against its own ledger copy before the eligible flow below.
	mainDB, mainProbe, mainVerify := o.DB, o.probe, o.verify
	fix := func(workspace string) error {
		return os.WriteFile(filepath.Join(workspace, "target.txt"), []byte("fixed\n"), 0600)
	}
	probe := func(edit func(string) error) prProbe {
		return func(context.Context, string, string) (prWorker, error) {
			return func(_ context.Context, workspace, _ string, job prsandbox.Job) error {
				if _, err := os.ReadFile(filepath.Join(workspace, prCommentsFileName)); err != nil {
					return err
				}
				if err := edit(workspace); err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(workspace, prRemediationReport), []byte("report\n"), 0600)
			}, nil
		}
	}
	seam := func(output string, err error) func(context.Context, string, string) (string, error) {
		return func(context.Context, string, string) (string, error) { return output, err }
	}
	negative := func(name string, p prProbe, v func(context.Context, string, string) (string, error), state, reason string) {
		t.Helper()
		o.DB, o.probe, o.verify = filepath.Join(dir, "ledger-"+name+".db"), p, v
		l, err := OpenLedger(t.Context(), o.DB)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.admitReview(t.Context(), report, reportPath, baseSHA, "dev", "independent"); err != nil {
			t.Fatal(err)
		}
		l.Close()
		d := run(true)
		if d.RemediationOutcome != "failed" || d.Verification == nil || d.Verification.State != state ||
			!strings.Contains(d.RemediationReason, reason) || d.Verification.Eligible || d.Verification.EvidencePath == "" {
			t.Fatalf("%s: %+v", name, d)
		}
		if evidence := mustReadRemediation(t, d.Verification.EvidencePath); !bytes.Contains(evidence, []byte(`"state":"`+state+`"`)) {
			t.Fatalf("%s: evidence not retained", name)
		}
	}
	negative("failing-test", probe(fix), seam("one test failed\n", errors.New("isolated verification failed")), "failed", "isolated verification did not pass")
	negative("unrelated-edit", probe(func(workspace string) error {
		if err := fix(workspace); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(workspace, "notes.txt"), []byte("extra\n"), 0600)
	}), seam("", nil), "failed", "unexpected changes outside the selected finding path")
	negative("cancelled", probe(fix), seam("", context.Canceled), "cancelled", "verification cancelled or timed out")
	negative("moved-head", probe(fix), func(ctx context.Context, path, script string) (string, error) {
		// The PR head moves while the check runs: still no push eligibility.
		// Replace every reference (headRefOid and commit OID) so the live
		// snapshot stays internally consistent.
		t.Setenv("PR_FIXTURE", strings.ReplaceAll(live, head, strings.Repeat("c", 40)))
		return "", nil
	}, "superseded", "changed or unavailable during verification")
	t.Setenv("PR_FIXTURE", live)
	o.DB, o.probe, o.verify = mainDB, mainProbe, mainVerify
	preview := run(false)
	if preview.Verification == nil || preview.Verification.Reviewer != "independent" || verified != 0 {
		t.Fatal("bad verification preview", preview)
	}
	if preview.State != "preview" || preview.Model != "spark/fixture" || preview.ReportPath != "" {
		t.Fatalf("unexpected remediation preview: %+v", preview)
	}
	completed := run(true)
	v := completed.Verification
	if verified != 1 || v == nil || v.State != "passed" || !v.Eligible || v.Reviewer != "independent" || v.Fixer != "other" || len(v.PatchSHA256) != 64 || !bytes.Contains(mustReadRemediation(t, v.PatchPath), []byte("+fixed")) || !bytes.Contains(mustReadRemediation(t, v.EvidencePath), []byte("one test passed")) {
		t.Fatalf("missing verified local evidence: %+v", v)
	}
	if d := run(true); d.State != "already_reserved" || verified != 1 {
		t.Fatal("remediation replayed", d)
	}
	if completed.State != "completed" || completed.RemediationOutcome != "completed" || len(completed.ChangedFiles) != 1 || completed.ChangedFiles[0] != "target.txt" || completed.ReportPath == "" || !completed.ReportPresent {
		t.Fatalf("unexpected remediation completion: %+v", completed)
	}
	base, err := os.ReadFile(filepath.Join(fx.dir, "target.txt"))
	if err != nil || string(base) != "original\n" {
		t.Fatalf("base checkout changed: %q err=%v", base, err)
	}
	wtData, err := os.ReadFile(filepath.Join(filepath.Dir(completed.ReportPath), "target.txt"))
	if err != nil || string(wtData) != "fixed\n" {
		t.Fatalf("worktree fix missing: %q err=%v", wtData, err)
	}
	// Auto mode without a verification script still launches and completes,
	// but its evidence is explicitly unverified and not push-eligible.
	autoDB := filepath.Join(dir, "ledger-auto.db")
	al, err := OpenLedger(t.Context(), autoDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := al.admitReview(t.Context(), report, reportPath, baseSHA, "dev", "independent"); err != nil {
		t.Fatal(err)
	}
	al.Close()
	o.DB = autoDB
	o.Policy.Remediation = &RemediationPolicy{Mode: "auto"}
	o.probe = probe(fix)
	verifyCalled := false
	o.verify = func(context.Context, string, string) (string, error) {
		verifyCalled = true
		return "", nil
	}
	auto := run(true)
	if verifyCalled || auto.State != "completed" || auto.RemediationOutcome != "completed" || auto.Verification == nil ||
		auto.Verification.State != "not_run" || auto.Verification.Eligible || auto.Verification.PatchSHA256 == "" ||
		auto.Verification.EvidencePath == "" || auto.Verification.FindingID == "" || auto.Launch == nil || auto.Launch.RunID == "" {
		t.Fatalf("auto remediation without verify: %+v", auto)
	}
}

func TestRemediationAutoSelection(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("remote", "add", "origin", "https://github.com/demo/api")
	if err := os.WriteFile(filepath.Join(repo, "target.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("-c", "user.name=F", "-c", "user.email=f@example.test", "commit", "-m", "base")
	base := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "target.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("-c", "user.name=F", "-c", "user.email=f@example.test", "commit", "-m", "head")
	head := git("rev-parse", "HEAD")

	ctx := context.Background()
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	id := reviewIdentity{Version: 1, Repo: "demo/api", PR: 3, Head: head, RunID: "review-auto"}
	medium := reviewFinding{Path: "target.txt", Line: 1, Severity: "medium", Evidence: "Medium issue"}
	high := reviewFinding{Path: "target.txt", Line: 1, Severity: "high", Evidence: "High issue"}
	report := reviewReport{id, "findings", []reviewFinding{medium, high}}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(t.TempDir(), "admitted.json")
	if err := os.WriteFile(reportPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ledger.admitReview(ctx, report, reportPath, base, "dev", "reviewer"); err != nil {
		t.Fatal(err)
	}
	src := activityValue{State: "CHANGES_REQUESTED"}
	snapshot := prSnapshot{State: "OPEN", Head: head, Items: map[string]activityValue{
		"review:R1": src,
		"decision":  {State: "CHANGES_REQUESTED"},
	}}
	target := prTarget{HeadRefName: "feature", BaseRefOID: base}
	target.Author.Login = "dev"
	job := PRJob{ID: "pr-auto", Action: "remediate", Number: 3, Head: head, Sources: map[string]activityValue{"review:R1": src}, ObservedAt: time.Now().UTC()}
	o := PRDispatchOptions{Repo: "demo/api", Checkout: repo, DB: filepath.Join(t.TempDir(), "unused.db"), Policy: PRPolicy{Repo: "demo/api", Remediation: &RemediationPolicy{Mode: "auto"}}}
	ev, comment, err := ledger.selectRemediation(ctx, o, job, target, snapshot)
	if err != nil {
		t.Fatalf("selectRemediation: %v", err)
	}
	want := newInlineComment(id, high).FindingID
	if ev == nil || ev.FindingID != want || ev.ReviewRun != id.RunID || ev.Path != "target.txt" || comment.Body != "High issue" {
		t.Fatalf("auto selection = %+v comment=%+v want=%s", ev, comment, want)
	}
	stale := job
	stale.Head = strings.Repeat("c", 40)
	if _, _, err := ledger.selectRemediation(ctx, o, stale, target, snapshot); err == nil || !strings.Contains(err.Error(), "stale or mismatched") {
		t.Fatalf("stale auto selection err = %v", err)
	}
	cleanLedger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "clean.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanLedger.Close()
	cleanID := id
	cleanID.RunID = "review-clean"
	cleanReport := reviewReport{cleanID, "no_findings", []reviewFinding{}}
	cleanData, _ := json.Marshal(cleanReport)
	cleanPath := filepath.Join(t.TempDir(), "clean.json")
	if err := os.WriteFile(cleanPath, cleanData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cleanLedger.admitReview(ctx, cleanReport, cleanPath, base, "dev", "reviewer"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cleanLedger.selectRemediation(ctx, o, job, target, snapshot); err == nil || !strings.Contains(err.Error(), "no accepted findings") {
		t.Fatalf("no-findings auto selection err = %v", err)
	}
}
