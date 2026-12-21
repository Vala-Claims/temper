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

func TestFetchPRComments(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$*" in
  *"nodes(ids:"*) printf '%s\n' "$COMMENTS_FIXTURE" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("COMMENTS_FIXTURE", `{"data":{"nodes":[{"__typename":"IssueComment","id":"IC_1","body":"Please rename this helper","updatedAt":"2026-12-17T06:00:00Z","url":"https://example.test/1"},{"__typename":"PullRequestReviewComment","id":"PRRC_1","body":"Why is this needed?","updatedAt":"2026-12-17T06:01:00Z","url":"https://example.test/2","path":"a.go","line":7}]}}`)
	job := PRJob{Action: "classify", Sources: map[string]activityValue{"comment:IC_1": {}, "inline:PRRC_1": {}}}
	got, err := fetchPRComments(context.Background(), "demo/api", job)
	if err != nil || len(got) != 2 {
		t.Fatalf("comments=%+v err=%v", got, err)
	}
	if got[0].NodeID != "IC_1" || got[0].Kind != "comment" || got[0].Body != "Please rename this helper" {
		t.Fatalf("unexpected first comment: %+v", got[0])
	}
	if got[1].NodeID != "PRRC_1" || got[1].Path != "a.go" || got[1].Line != 7 {
		t.Fatalf("unexpected inline comment: %+v", got[1])
	}
}

func TestFetchPRCommentsRejectsPartialOrOversizedResponses(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"malformed", `{"data":`},
		{"missing node", `{"data":{"nodes":[{"__typename":"IssueComment","id":"IC_1","body":"x"}]}}`},
		{"wrong type", `{"data":{"nodes":[{"__typename":"PullRequestReviewComment","id":"IC_1","body":"x"},{"__typename":"PullRequestReviewComment","id":"PRRC_1","body":"y"}]}}`},
		{"error response", `{"errors":[{}],"data":{"nodes":[]}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$COMMENTS_FIXTURE\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("COMMENTS_FIXTURE", tc.body)
			job := PRJob{Action: "classify", Sources: map[string]activityValue{"comment:IC_1": {}, "inline:PRRC_1": {}}}
			if _, err := fetchPRComments(context.Background(), "demo/api", job); err == nil {
				t.Fatal("accepted malformed comment response")
			}
		})
	}
	t.Run("too many", func(t *testing.T) {
		src := map[string]activityValue{}
		for i := 0; i < maxClassifyComments+1; i++ {
			id := "C" + strings.Repeat("x", i)
			src["comment:"+id] = activityValue{}
		}
		if _, err := fetchPRComments(context.Background(), "demo/api", PRJob{Action: "classify", Sources: src}); err == nil {
			t.Fatal("accepted oversized comment batch")
		}
	})
	if got := limitCommentBody(strings.Repeat("a", maxCommentBodyBytes+10)); !strings.HasSuffix(got, "[comment truncated]") || len(got) > maxCommentBodyBytes+30 {
		t.Fatalf("unexpected truncated body length %d", len(got))
	}
}

func TestWritePRCommentsModeAndContent(t *testing.T) {
	dir := t.TempDir()
	comments := []prComment{{NodeID: "IC_1", Kind: "comment", Body: "private body"}}
	if err := writePRComments(dir, "demo/api", 7, strings.Repeat("a", 40), comments); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, prCommentsFileName)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v err=%v", info, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("private body")) || !bytes.Contains(data, []byte("IC_1")) {
		t.Fatalf("comment file missing content: %s", data)
	}
}

func TestPRDispatchClassify(t *testing.T) {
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
[ "$1 $2" = 'api graphql' ] || exit 1
case "$*" in
  *"nodes(ids:"*) printf '%s\n' "$COMMENTS_FIXTURE" ;;
  *) printf '%s\n' "$PR_FIXTURE" ;;
esac
`)
	file("hermes", `#!/bin/sh
[ "$1 $2 $3 $4" = 'quota status --cached --json' ] || exit 1
printf '%s\n' "$QUOTA_FIXTURE"
`)
	now := time.Now().UTC().Add(-time.Second)
	t.Setenv("QUOTA_FIXTURE", `{"fetched_at":"`+now.Format(time.RFC3339)+`","providers":{"omp":{"windows":[{"used_percent":15,"reset_at":"`+now.Add(time.Hour).Format(time.RFC3339)+`"}]}}}`)
	fixture := strings.NewReplacer("acme/demo", "demo/api", strings.Repeat("a", 40), head).Replace(activityFixture)
	node := strings.TrimSuffix(strings.SplitN(fixture, `"nodes":[`, 2)[1], `]}}}}`)
	live := `{"data":{"repository":{"nameWithOwner":"demo/api","pullRequest":{"author":{"login":"dev"},"baseRefOid":"` + head + `","isCrossRepository":false,` + node[1:] + `}}}`
	t.Setenv("PR_FIXTURE", live)
	t.Setenv("COMMENTS_FIXTURE", `{"data":{"nodes":[{"__typename":"IssueComment","id":"C","body":"Please rename this helper","updatedAt":"t","url":"u"},{"__typename":"PullRequestReviewComment","id":"L","body":"Why is this needed?","updatedAt":"t","path":"a.go","line":7,"url":"u"}]}}`)
	path := file("state.json", `{"version":1,"repo":"demo/api","prs":{}}`)
	if err := pollPRs(t.Context(), "demo/api", path, &bytes.Buffer{}, activityFeed(t, fixture)); err != nil {
		t.Fatal(err)
	}
	inventory := file("workers.json", `{"workers":[{"id":"omp","identity":"other","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["review"],"hermes_quota_key":"omp","capacity":1,"health":"ready","observed_at":"`+now.Format(time.RFC3339)+`","valid_for_seconds":600}]}`)
	o := PRDispatchOptions{probe: fixturePRProbe, Config: config.Defaults(), Repo: "demo/api", State: path, Workers: inventory, Checkout: fx.dir, DB: filepath.Join(dir, "ledger.db"), Policy: PRPolicy{Repo: "demo/api", NotBefore: now, Routes: []string{"classify"}, Builders: map[string]string{"dev": "worker"}, Models: map[string]string{"omp": "spark/fixture"}}}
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
		if bytes.Contains(out.Bytes(), []byte("Please rename this helper")) || bytes.Contains(out.Bytes(), []byte("Why is this needed?")) {
			t.Fatal("comment body leaked into decision output")
		}
		return d, out.String()
	}
	preview, _ := run(false)
	if preview.State != "preview" || len(preview.CommentIDs) != 2 || preview.CommentIDs[0] != "C" || preview.CommentIDs[1] != "L" || preview.ReportPath != "" {
		t.Fatalf("unexpected classify preview: %+v", preview)
	}
	o.probe = validAuxProbe(t)
	completed, _ := run(true)
	if completed.State != "completed" || completed.ReportPath == "" ||
		completed.ReportStatus != "classified" || completed.ReportItemCount == nil || *completed.ReportItemCount != 2 ||
		completed.AcceptedReportPath != filepath.Join(filepath.Dir(completed.ReportPath), "temper-pr-report.json") {
		t.Fatalf("unexpected classify completion: %+v", completed)
	}
	commentsPath := filepath.Join(filepath.Dir(completed.ReportPath), prCommentsFileName)
	data, err := os.ReadFile(commentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("Please rename this helper")) || !bytes.Contains(data, []byte("Why is this needed?")) {
		t.Fatalf("comment input missing from worktree: %s", data)
	}
}
