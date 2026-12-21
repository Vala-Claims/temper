package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRefreshHermesQuotaArgs(t *testing.T) {
	for _, tc := range []struct {
		profile string
		args    string
	}{
		{"vala", "--profile\nvala\nquota\nstatus\n--json\n--max-age\n600\n"},
		{"", "quota\nstatus\n--json\n--max-age\n600\n"},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			dir := t.TempDir()
			argsFile := filepath.Join(dir, "args")
			script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ARGS_FILE\"\n"
			if err := os.WriteFile(filepath.Join(dir, "hermes"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("ARGS_FILE", argsFile)
			if err := RefreshHermesQuota(context.Background(), tc.profile); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.args {
				t.Fatalf("args:\n%q\nwant:\n%q", got, tc.args)
			}
		})
	}
}

func TestRefreshHermesQuotaFailureIsBounded(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hermes"), []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := RefreshHermesQuota(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("err=%v", err)
	}
	// The timeout path must return promptly rather than waiting on the child.
	if err := os.WriteFile(filepath.Join(dir, "hermes"), []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := RefreshHermesQuota(ctx, "")
	if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v elapsed=%v", err, time.Since(start))
	}
}

func TestDispatchPRJobsIdleDoesNotRefreshQuota(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	if err := os.WriteFile(state, []byte(`{"version":1,"repo":"demo/api","prs":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(dir, "called")
	if err := os.WriteFile(filepath.Join(dir, "hermes"), []byte("#!/bin/sh\nprintf called > \"$ARGS_FILE\"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ARGS_FILE", argsFile)
	var out, warnings bytes.Buffer
	o := PRDispatchOptions{Repo: "demo/api", State: state, DB: filepath.Join(dir, "ledger.db"), RefreshQuota: true, Stderr: &warnings}
	if err := DispatchPRJobs(context.Background(), o, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"state":"idle"`) || warnings.Len() != 0 {
		t.Fatalf("out=%s warnings=%s", out.String(), warnings.String())
	}
	if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
		t.Fatal("idle dispatch invoked quota refresh")
	}
}

func TestDispatchPRJobsRefreshQuotaBeforeSelection(t *testing.T) {
	// A valid job must invoke the refresh exactly as the CLI does; failure is
	// reported to stderr but does not abort the JSON decision.
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	now := time.Now().UTC()
	job := PRJob{Number: 1, Action: "review", Head: strings.Repeat("a", 40), ObservedAt: now}
	job.ID = job.key("demo/api")
	body, _ := json.Marshal(prCheckpoint{Version: 1, Repo: "demo/api", LastChange: now, PRs: map[int]prSnapshot{1: {State: "OPEN", Head: job.Head, Items: map[string]activityValue{"draft": {State: "false"}}}}, Jobs: []PRJob{job}})
	if err := os.WriteFile(state, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hermes"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out, warnings bytes.Buffer
	o := PRDispatchOptions{Repo: "demo/api", State: state, DB: filepath.Join(dir, "ledger.db"), RefreshQuota: true, Stderr: &warnings, Workers: filepath.Join(dir, "missing.json"), Checkout: dir}
	err := DispatchPRJobs(context.Background(), o, &out)
	if err == nil || !strings.Contains(out.String(), `"state":"error"`) || !strings.Contains(warnings.String(), "quota refresh warning") {
		t.Fatalf("err=%v out=%s warnings=%s", err, out.String(), warnings.String())
	}
}
