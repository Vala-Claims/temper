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
	"github.com/Vala-Claims/temper/internal/run"
)

func TestPRDispatchTimeoutReleasesClaim(t *testing.T) {
	for _, mode := range []string{"timeout", "failure", "cancel"} {
		t.Run(mode, func(t *testing.T) { testIsolatedFailure(t, mode) })
	}
}

func testIsolatedFailure(t *testing.T, mode string) {
	fx := newForegroundLaunchFixture(t, "omp", "spark", "omp", "omp", "spark/fixture")
	dir := t.TempDir()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	sha, err := exec.Command(gitBin, "-C", fx.dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(sha))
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
	file("gh", "#!/bin/sh\n[ \"$1 $2\" = 'api graphql' ] || exit 1\nprintf '%s\\n' \"$PR_FIXTURE\"\n")
	file("hermes", "#!/bin/sh\n[ \"$1 $2 $3 $4\" = 'quota status --cached --json' ] || exit 1\nprintf '%s\\n' \"$QUOTA_FIXTURE\"\n")
	now := time.Now().UTC().Add(-time.Second)
	t.Setenv("QUOTA_FIXTURE", `{"fetched_at":"`+now.Format(time.RFC3339)+`","providers":{"omp":{"windows":[{"used_percent":15,"reset_at":"`+now.Add(time.Hour).Format(time.RFC3339)+`"}]}}}`)
	fixture := strings.NewReplacer("acme/demo", "demo/api", strings.Repeat("a", 40), head).Replace(activityFixture)
	node := strings.TrimSuffix(strings.SplitN(fixture, `"nodes":[`, 2)[1], `]}}}}`)
	live := `{"data":{"repository":{"nameWithOwner":"demo/api","pullRequest":{"author":{"login":"dev"},"baseRefOid":"` + head + `","isCrossRepository":false,` + node[1:] + `}}}`
	t.Setenv("PR_FIXTURE", live)
	path := file("state.json", `{"version":1,"repo":"demo/api","prs":{}}`)
	if err := pollPRs(t.Context(), "demo/api", path, &bytes.Buffer{}, activityFeed(t, fixture)); err != nil {
		t.Fatal(err)
	}
	inventory := file("workers.json", `{"workers":[{"id":"omp","identity":"other","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["review"],"hermes_quota_key":"omp","capacity":1,"health":"ready","observed_at":"`+now.Format(time.RFC3339)+`","valid_for_seconds":600}]}`)
	dbPath := filepath.Join(dir, "ledger.db")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	want := run.StateFailed
	if mode == "cancel" {
		want = run.StateCancelled
	}
	slowPRProbe := func(context.Context, string, string) (prWorker, error) {
		return func(ctx context.Context, _, _ string, _ prsandbox.Job) error {
			if mode == "failure" {
				return errors.New("sensitive fixture message")
			}
			if mode == "cancel" {
				cancel()
			}
			<-ctx.Done()
			return ctx.Err()
		}, nil
	}
	o := PRDispatchOptions{probe: slowPRProbe, Apply: true, Config: config.Defaults(), Repo: "demo/api", State: path, Workers: inventory, Checkout: fx.dir, DB: dbPath, Policy: PRPolicy{Repo: "demo/api", NotBefore: now, Routes: []string{"review"}, Builders: map[string]string{"dev": "worker"}, Models: map[string]string{"omp": "spark/fixture"}, MaxConcurrent: 1}}
	var out bytes.Buffer
	if err := DispatchPRJobs(ctx, o, &out); err != nil {
		t.Fatalf("timeout cleanup failed: %v out=%s", err, out.String())
	}
	var d prDecision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "sensitive fixture") || d.State != want || d.Launch == nil || d.Launch.RunID == "" || d.Launch.State != want || !strings.Contains(d.Reason, "dispatch claim released") {
		t.Fatalf("unexpected timeout result: %+v out=%s", d, out.String())
	}
	ledger, err := OpenLedger(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	claims, err := ledger.DispatchClaims(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range claims {
		if c.Held {
			t.Fatalf("claim still held after timeout: %+v", c)
		}
	}
	mgr, err := run.Open(config.Defaults(), fx.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	stored, err := mgr.Store.GetRun(t.Context(), d.Launch.RunID)
	if err != nil || stored.State != want {
		t.Fatalf("run state=%q err=%v", stored.State, err)
	}
}
