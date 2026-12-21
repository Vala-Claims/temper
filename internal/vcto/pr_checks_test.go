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
)

func TestFetchPRChecks(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$*" in
  *"nodes(ids:"*) printf '%s\n' "$CHECKS_FIXTURE" ;;
  *"annotations"*) printf '%s\n' "$ANNOTATIONS_FIXTURE" ;;
  *"check-runs/123"*) printf '%s\n' "$CHECK_RUN_FIXTURE" ;;
  *"run view"*) printf '%s\n' "$LOG_FIXTURE" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CHECKS_FIXTURE", `{"data":{"nodes":[{"__typename":"CheckRun","id":"CR_1","name":"CI","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://example.test/1","databaseId":123,"checkSuite":{"workflowRun":{"databaseId":999,"workflow":{"name":"Tests"}}}}]}}`)
	t.Setenv("CHECK_RUN_FIXTURE", `{"output":{"title":"CI failed","summary":"Unit tests failed","text":"details"}}`)
	t.Setenv("ANNOTATIONS_FIXTURE", `[{"path":"a.go","start_line":2,"end_line":3,"annotation_level":"failure","title":"test","message":"boom"}]`)
	t.Setenv("LOG_FIXTURE", "CI\tRun tests\tFAIL: TestThing\nCI\tRun tests\tTOKEN=ghp_abcdefghijklmnopqrstuvwxyz123456\n")
	job := PRJob{Action: "investigate", Sources: map[string]activityValue{"check:CR_1": {Name: "CI", Conclusion: "FAILURE"}}}
	got, err := fetchPRChecks(context.Background(), "demo/api", job)
	if err != nil || len(got) != 1 {
		t.Fatalf("checks=%+v err=%v", got, err)
	}
	c := got[0]
	if c.Kind != "check" || c.Name != "CI" || c.Conclusion != "FAILURE" || c.DatabaseID != 123 || c.WorkflowRun != 999 || c.Workflow != "Tests" {
		t.Fatalf("unexpected check metadata: %+v", c)
	}
	if c.LogStatus != "available" || len(c.FailedSteps) != 1 || c.FailedSteps[0] != "Run tests" {
		t.Fatalf("unexpected log summary: %+v", c)
	}
	if strings.Contains(c.LogExcerpt, "ghp_") || !strings.Contains(c.LogExcerpt, "[redacted]") {
		t.Fatalf("log secret not redacted: %s", c.LogExcerpt)
	}
	if len(c.Annotations) != 1 || c.Annotations[0].Path != "a.go" || c.Annotations[0].Message != "boom" {
		t.Fatalf("unexpected annotations: %+v", c.Annotations)
	}
}

func TestFetchPRChecksMissingLogsAndLegacyStatus(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$*" in
  *"nodes(ids:"*) printf '%s\n' "$CHECKS_FIXTURE" ;;
  *"annotations"*) printf '[]\n' ;;
  *"check-runs/123"*) printf '{"output":{}}\n' ;;
  *"run view"*) exit 1 ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CHECKS_FIXTURE", `{"data":{"nodes":[{"__typename":"CheckRun","id":"CR_1","name":"CI","status":"COMPLETED","conclusion":"TIMED_OUT","detailsUrl":"","databaseId":123,"checkSuite":{"workflowRun":{"databaseId":999,"workflow":null}}}]}}`)
	job := PRJob{Action: "investigate", Sources: map[string]activityValue{"check:CR_1": {Name: "CI", Conclusion: "TIMED_OUT"}, "status:ST_1": {Name: "old-status", State: "FAILURE"}}}
	got, err := fetchPRChecks(context.Background(), "demo/api", job)
	if err != nil || len(got) != 2 {
		t.Fatalf("checks=%+v err=%v", got, err)
	}
	if got[0].LogStatus != "unavailable" || len(got[0].Limitations) == 0 {
		t.Fatalf("missing log not reported: %+v", got[0])
	}
	if got[1].Kind != "status" || got[1].LogStatus != "not_applicable" || len(got[1].Limitations) == 0 {
		t.Fatalf("legacy status not reported: %+v", got[1])
	}
}

func TestFetchPRChecksRejectsMalformed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$CHECKS_FIXTURE\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	job := PRJob{Action: "investigate", Sources: map[string]activityValue{"check:CR_1": {Name: "CI", Conclusion: "FAILURE"}}}
	for _, body := range []string{`{"data":`, `{"errors":[{}],"data":{"nodes":[]}}`, `{"data":{"nodes":[null]}}`, `{"data":{"nodes":[{"__typename":"StatusContext","id":"CR_1"}]}}`} {
		t.Setenv("CHECKS_FIXTURE", body)
		if _, err := fetchPRChecks(context.Background(), "demo/api", job); err == nil {
			t.Fatalf("accepted malformed fixture %s", body)
		}
	}
	src := map[string]activityValue{}
	for i := 0; i < maxInvestigateContexts+1; i++ {
		src["check:C"+strings.Repeat("x", i)] = activityValue{}
	}
	if _, err := fetchPRChecks(context.Background(), "demo/api", PRJob{Action: "investigate", Sources: src}); err == nil {
		t.Fatal("accepted oversized context batch")
	}
}

func TestWritePRChecksMode(t *testing.T) {
	dir := t.TempDir()
	if err := writePRChecks(dir, "demo/api", 7, strings.Repeat("a", 40), []prCheckDetails{{NodeID: "CR_1", Kind: "check", Name: "CI", LogStatus: "available"}}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, prChecksFileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v err=%v", info, err)
	}
}

func TestPRDispatchInvestigate(t *testing.T) {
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
	head := strings.TrimSpace(string(sha))
	t.Setenv("REAL_GIT", git)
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
  *"nodes(ids:"*) printf '%s\n' "$CHECKS_FIXTURE" ;;
  *"annotations"*) printf '[]\n' ;;
  *"check-runs/123"*) printf '%s\n' "$CHECK_RUN_FIXTURE" ;;
  *"run view"*) printf '%s\n' "$LOG_FIXTURE" ;;
  *"api graphql"*) printf '%s\n' "$PR_FIXTURE" ;;
  *) exit 1 ;;
esac
`)
	file("hermes", `#!/bin/sh
[ "$1 $2 $3 $4" = 'quota status --cached --json' ] || exit 1
printf '%s\n' "$QUOTA_FIXTURE"
`)
	now := time.Now().UTC().Add(-time.Second)
	t.Setenv("QUOTA_FIXTURE", `{"fetched_at":"`+now.Format(time.RFC3339)+`","providers":{"omp":{"windows":[{"used_percent":15,"reset_at":"`+now.Add(time.Hour).Format(time.RFC3339)+`"}]}}}`)
	t.Setenv("CHECKS_FIXTURE", `{"data":{"nodes":[{"__typename":"CheckRun","id":"K","name":"CI","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://example.test/1","databaseId":123,"checkSuite":{"workflowRun":{"databaseId":999,"workflow":{"name":"Tests"}}}}]}}`)
	t.Setenv("CHECK_RUN_FIXTURE", `{"output":{"title":"CI failed","summary":"Unit tests failed","text":"details"}}`)
	t.Setenv("LOG_FIXTURE", "CI\tRun tests\tFAIL: TestThing\nCI\tRun tests\tTOKEN=ghp_abcdefghijklmnopqrstuvwxyz123456\n")
	fixture := strings.NewReplacer("acme/demo", "demo/api", strings.Repeat("a", 40), head, `"status":"IN_PROGRESS","conclusion":null`, `"status":"COMPLETED","conclusion":"FAILURE"`).Replace(activityFixture)
	node := strings.TrimSuffix(strings.SplitN(fixture, `"nodes":[`, 2)[1], `]}}}}`)
	live := `{"data":{"repository":{"nameWithOwner":"demo/api","pullRequest":{"author":{"login":"dev"},"baseRefOid":"` + head + `","isCrossRepository":false,` + node[1:] + `}}}`
	t.Setenv("PR_FIXTURE", live)
	path := file("state.json", `{"version":1,"repo":"demo/api","prs":{}}`)
	if err := pollPRs(t.Context(), "demo/api", path, &bytes.Buffer{}, activityFeed(t, fixture)); err != nil {
		t.Fatal(err)
	}
	inventory := file("workers.json", `{"workers":[{"id":"omp","identity":"other","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["review"],"hermes_quota_key":"omp","capacity":1,"health":"ready","observed_at":"`+now.Format(time.RFC3339)+`","valid_for_seconds":600}]}`)
	o := PRDispatchOptions{probe: fixturePRProbe, Config: config.Defaults(), Repo: "demo/api", State: path, Workers: inventory, Checkout: fx.dir, DB: filepath.Join(dir, "ledger.db"), Policy: PRPolicy{Repo: "demo/api", NotBefore: now, Routes: []string{"investigate"}, Builders: map[string]string{"dev": "worker"}, Models: map[string]string{"omp": "spark/fixture"}}}
	run := func(apply bool) (prDecision, string) {
		t.Helper()
		o.Apply = apply
		var out bytes.Buffer
		if err := DispatchPRJobs(t.Context(), o, &out); err != nil {
			t.Fatal(err)
		}
		var d prDecision
		if err := json.Unmarshal(out.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(out.Bytes(), []byte("ghp_")) || bytes.Contains(out.Bytes(), []byte("FAIL: TestThing")) {
			t.Fatal("CI log leaked into decision output")
		}
		return d, out.String()
	}
	preview, _ := run(false)
	if preview.State != "preview" || len(preview.CheckIDs) != 1 || preview.CheckIDs[0] != "K" || preview.ReportPath != "" {
		t.Fatalf("unexpected investigate preview: %+v", preview)
	}
	o.probe = validAuxProbe(t)
	completed, _ := run(true)
	if completed.State != "completed" || completed.ReportPath == "" ||
		completed.ReportStatus != "investigated" || completed.ReportItemCount == nil || *completed.ReportItemCount != 1 ||
		completed.AcceptedReportPath != filepath.Join(filepath.Dir(completed.ReportPath), "temper-pr-report.json") {
		t.Fatalf("unexpected investigate completion: %+v", completed)
	}
	checksPath := filepath.Join(filepath.Dir(completed.ReportPath), prChecksFileName)
	data, err := os.ReadFile(checksPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("ghp_")) || !bytes.Contains(data, []byte("[redacted]")) || !bytes.Contains(data, []byte("Run tests")) {
		t.Fatalf("unexpected checks payload: %s", data)
	}
}
