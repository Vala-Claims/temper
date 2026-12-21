package vcto

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeWorkerBinaries(t *testing.T, dir string, codex string) {
	t.Helper()
	files := map[string]string{
		"codex":        codex,
		"claude":       "#!/bin/sh\nif [ \"$1 $2\" = 'auth status' ]; then printf '{\"loggedIn\":true,\"authMethod\":\"claude.ai\"}\\n'; else exit 1; fi\n",
		"cursor-agent": "#!/bin/sh\nif [ \"$1 $2\" = 'status --format' ]; then printf '{\"isAuthenticated\":true,\"hasAccessToken\":true,\"hasRefreshToken\":true}\\n'; else exit 1; fi\n",
		"omp":          "#!/bin/sh\necho omp/19.7.0\n",
		"opencode":     "#!/bin/sh\necho 1.19.6\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkerHealthRefreshAllReady(t *testing.T) {
	bin := t.TempDir()
	writeFakeWorkerBinaries(t, bin, "#!/bin/sh\necho 'Logged in using ChatGPT'\n")
	t.Setenv("PATH", bin)
	spark := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen4-35b-a3b"}]}`))
	}))
	defer spark.Close()
	path := filepath.Join(t.TempDir(), "workers.json")
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	initial := `{"workers":[` +
		`{"id":"codex","identity":"c","agent":"codex","provider":"openai","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2000-01-01T00:00:00Z","valid_for_seconds":60,"capacity":1,"hermes_quota_key":"openai-codex"},` +
		`{"id":"claude","identity":"a","agent":"claude-code","provider":"anthropic","repos":["demo/api"],"roles":["review"],"health":"ready","observed_at":"2000-01-01T00:00:00Z","valid_for_seconds":60,"capacity":1,"hermes_quota_key":"anthropic"},` +
		`{"id":"cursor","identity":"x","agent":"cursor","provider":"cursor","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2000-01-01T00:00:00Z","valid_for_seconds":60,"capacity":1,"hermes_quota_key":"cursor"},` +
		`{"id":"omp","identity":"o","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2000-01-01T00:00:00Z","valid_for_seconds":60,"capacity":1,"hermes_quota_key":"omp"},` +
		`{"id":"opencode","identity":"p","agent":"opencode","provider":"opencode","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2000-01-01T00:00:00Z","valid_for_seconds":60,"capacity":1,"hermes_quota_key":"opencode"}]}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := RefreshWorkerHealth(context.Background(), WorkerHealthOptions{WorkersPath: path, ValidFor: 30 * time.Minute, SparkURL: spark.URL})
	if err != nil || !report.Ready || len(report.Workers) != 5 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	if report.DryRun {
		t.Fatal("default refresh must not be dry run")
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v err=%v", info, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	workers, err := ReadWorkerInventory(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range workers {
		if w.Health != "ready" || w.HealthReason != "" || w.ValidForSeconds != 1800 || !w.ObservedAt.After(old) {
			t.Fatalf("worker not refreshed: %+v", w)
		}
	}
	// Dry-run is read-only.
	before, _ := os.ReadFile(path)
	report, err = RefreshWorkerHealth(context.Background(), WorkerHealthOptions{WorkersPath: path, DryRun: true, ValidFor: 30 * time.Minute, SparkURL: spark.URL})
	if err != nil || !report.DryRun || !report.Ready {
		t.Fatalf("dry run=%+v err=%v", report, err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("dry-run changed inventory")
	}
}

func TestWorkerHealthFailurePreservesInventory(t *testing.T) {
	base := t.TempDir()
	good := filepath.Join(base, "good.json")
	content := `{"workers":[{"id":"codex","identity":"c","agent":"codex","provider":"openai","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2000-01-01T00:00:00Z","valid_for_seconds":60,"capacity":1,"hermes_quota_key":"openai-codex"}]}`
	if err := os.WriteFile(good, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, ctx context.Context, opts WorkerHealthOptions) (WorkerHealthReport, error) {
		t.Helper()
		before, err := os.ReadFile(opts.WorkersPath)
		if err != nil {
			t.Fatal(err)
		}
		report, err := RefreshWorkerHealth(ctx, opts)
		after, _ := os.ReadFile(opts.WorkersPath)
		if string(before) != string(after) {
			t.Fatal("failed health pass modified inventory")
		}
		return report, err
	}

	t.Run("missing binary", func(t *testing.T) {
		bin := t.TempDir()
		writeFakeWorkerBinaries(t, bin, "#!/bin/sh\necho 'Logged in using ChatGPT'\n")
		_ = os.Remove(filepath.Join(bin, "codex"))
		t.Setenv("PATH", bin)
		report, err := run(t, context.Background(), WorkerHealthOptions{WorkersPath: good, ValidFor: time.Minute})
		if err == nil || report.Ready || report.Workers[0].Health != "unavailable" || !strings.Contains(report.Workers[0].Reason, "binary not found") {
			t.Fatalf("report=%+v err=%v", report, err)
		}
	})

	t.Run("failed auth does not leak output", func(t *testing.T) {
		bin := t.TempDir()
		writeFakeWorkerBinaries(t, bin, "#!/bin/sh\necho 'SECRET-TOKEN API key'\n")
		t.Setenv("PATH", bin)
		report, err := run(t, context.Background(), WorkerHealthOptions{WorkersPath: good, ValidFor: time.Minute})
		if err == nil || report.Ready || report.Workers[0].Health != "auth_failed" || strings.Contains(report.Workers[0].Reason, "SECRET-TOKEN") {
			t.Fatalf("report=%+v err=%v", report, err)
		}
	})

	t.Run("endpoint timeout", func(t *testing.T) {
		bin := t.TempDir()
		writeFakeWorkerBinaries(t, bin, "#!/bin/sh\necho 'Logged in using ChatGPT'\n")
		t.Setenv("PATH", bin)
		spark := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		defer spark.Close()
		path := filepath.Join(base, "spark.json")
		body := `{"workers":[{"id":"omp","identity":"o","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2000-01-01T00:00:00Z","valid_for_seconds":60,"capacity":1,"hermes_quota_key":"omp"}]}`
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		report, err := run(t, ctx, WorkerHealthOptions{WorkersPath: path, ValidFor: time.Minute, SparkURL: spark.URL})
		if err == nil || report.Ready || report.Workers[0].Health != "timeout" || !strings.Contains(report.Workers[0].Reason, "timed out") {
			t.Fatalf("report=%+v err=%v", report, err)
		}
	})

	t.Run("malformed inventory", func(t *testing.T) {
		bad := filepath.Join(base, "bad.json")
		if err := os.WriteFile(bad, []byte(`{"workers":`), 0o600); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(bad)
		report, err := RefreshWorkerHealth(context.Background(), WorkerHealthOptions{WorkersPath: bad, ValidFor: time.Minute})
		after, _ := os.ReadFile(bad)
		if err == nil || report.Ready || string(before) != string(after) {
			t.Fatalf("report=%+v err=%v", report, err)
		}
	})

	t.Run("dry-run returns report despite failure", func(t *testing.T) {
		bin := t.TempDir()
		writeFakeWorkerBinaries(t, bin, "#!/bin/sh\necho 'Logged in using ChatGPT'\n")
		_ = os.Remove(filepath.Join(bin, "codex"))
		t.Setenv("PATH", bin)
		report, err := RefreshWorkerHealth(context.Background(), WorkerHealthOptions{WorkersPath: good, DryRun: true, ValidFor: time.Minute})
		if err != nil || report.Ready || report.Workers[0].Health != "unavailable" {
			t.Fatalf("report=%+v err=%v", report, err)
		}
	})
}

func TestWorkerHealthReportJSONNoSecrets(t *testing.T) {
	report := WorkerHealthReport{ObservedAt: time.Unix(0, 0).UTC(), Ready: false, Workers: []WorkerHealth{{ID: "x", Health: "auth_failed", Reason: "ChatGPT login required"}}}
	data, _ := json.Marshal(report)
	if strings.Contains(string(data), "SECRET-TOKEN") {
		t.Fatal("secret leaked")
	}
}
