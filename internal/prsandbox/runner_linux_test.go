package prsandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	RunBridge()
	if os.Args[0] == "/bin/omp" {
		if os.Args[1] == "--version" {
			os.Exit(0)
		}
		raw := os.Args[len(os.Args)-1]
		goal := raw
		if strings.HasPrefix(raw, "@") {
			if b, err := os.ReadFile(strings.TrimPrefix(raw, "@")); err == nil {
				goal = string(b)
			}
		}
		if !fakeWorker(goal, raw) {
			os.Exit(1)
		}
		fmt.Println("completed")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeWorker(goal, raw string) bool {
	if strings.HasPrefix(goal, "timeout") {
		time.Sleep(time.Minute)
		return false
	}
	if strings.HasPrefix(goal, "fail") {
		fmt.Fprintln(os.Stderr, "sensitive test detail")
		return false
	}
	if strings.HasPrefix(goal, "unsafe-report") {
		return os.Symlink("/work/source", outputDir+"/temper-pr-report.json") == nil
	}
	if strings.HasPrefix(goal, "edit") {
		return os.WriteFile("source", []byte("fixed"), 0600) == nil && os.WriteFile(outputDir+"/temper-pr-report.md", []byte("edited"), 0600) == nil
	}
	if os.Getenv("PR_FIXTURE_SECRET") != "" || os.Getenv("SSH_AUTH_SOCK") != "" || os.Geteuid() == 0 {
		return false
	}
	for _, name := range []string{".git", ".env", "link", "/run/postgresql", "/run/user", "/bin/sudo", "/usr/bin/sudo"} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			return false
		}
	}
	if !strings.HasPrefix(raw, "@") {
		if _, err := os.Lstat(goal); !os.IsNotExist(err) {
			return false
		}
	}
	if exec.Command("sudo", "-n", "true").Run() == nil || os.WriteFile("source", []byte("bad"), 0600) == nil {
		return false
	}
	if b, err := os.ReadFile("source"); err != nil || string(b) != "original" {
		return false
	}
	if c, err := net.DialTimeout("tcp", string(mustRead("host-addr")), time.Second); err == nil {
		c.Close()
		return false
	}
	var cfg struct {
		Providers map[string]struct {
			BaseURL string `json:"baseUrl"`
		}
	}
	if json.Unmarshal(mustRead("/home/worker/.omp/agent/models.yml"), &cfg) != nil {
		return false
	}
	resp, err := http.Post(cfg.Providers["spark"].BaseURL+"/chat/completions", "application/json", strings.NewReader(`{"model":"fixture","messages":[{"role":"user","content":"test"}]}`))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(b), "[DONE]") {
		return false
	}
	return os.WriteFile(outputDir+"/temper-pr-report.md", []byte("report"), 0600) == nil
}

func mustRead(path string) []byte {
	b, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	return b
}

// Explicit opt-in: a host without usable namespaces must never count as a pass.
func TestLinuxBoundary(t *testing.T) {
	if os.Getenv("TEMPER_TEST_BWRAP") != "1" {
		t.Skip("set TEMPER_TEST_BWRAP=1 on a non-root Linux host with Bubblewrap")
	}
	var calls atomic.Int32
	var sent atomic.Bool
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// OMP may probe the model before sending a tool-enabled turn.
		var request struct{ Tools []json.RawMessage }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if len(request.Tools) > 0 && sent.CompareAndSwap(false, true) {
			// Drive the installed CLI's real write tool, without calling a model.
			fmt.Fprint(w, `data: {"id":"fixture","object":"chat.completion.chunk","model":"fixture","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_test","type":"function","function":{"name":"write","arguments":"{\"path\":\".temper-output/temper-pr-report.md\",\"content\":\"fixture report\"}"}}]},"finish_reason":null}]}

data: {"id":"fixture","object":"chat.completion.chunk","model":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
			return
		}
		fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"model\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	dir := t.TempDir()
	work := filepath.Join(t.TempDir(), "worktrees", "run")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dir, "sentinel")
	for path, data := range map[string]string{sentinel: "private", work + "/source": "original", work + "/.git": "private", work + "/.env": "fake", work + "/host-addr": up.Listener.Addr().String(), work + "/pr-comments.json": `{"schema_version":1,"comments":[]}`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(sentinel, work+"/link"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PR_FIXTURE_SECRET", "private")
	t.Setenv("SSH_AUTH_SOCK", sentinel)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, dir+"/omp"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	r, err := Probe(ctx, up.URL, "spark/fixture")
	if err != nil {
		t.Fatal(err)
	}
	if bin := os.Getenv("TEMPER_TEST_BINARY"); bin != "" {
		r.self = bin
	}
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	r.transport = up.Client().Transport.(*http.Transport).Clone()
	job := Job{Action: "classify"}
	if err := r.Run(ctx, work, sentinel, job); err != nil {
		t.Fatal(err)
	}
	if string(mustRead(work+"/temper-pr-report.md")) != "report" || calls.Load() != 1 {
		t.Fatal("no report or inference")
	}
	if err := os.Remove(work + "/temper-pr-report.md"); err != nil {
		t.Fatal(err)
	}
	if err := r.Run(ctx, work, "fail", job); err != errFailed {
		t.Fatal("unsafe failure", err)
	}
	if log := string(mustRead(filepath.Join(filepath.Dir(filepath.Dir(work)), "pr-logs", "run.log"))); !strings.Contains(log, "cause=exit status") {
		t.Fatal("failed run left no transcript", log)
	}
	short, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stop()
	if err := r.Run(short, work, "timeout", job); err != context.DeadlineExceeded {
		t.Fatal("timeout", err)
	}
	if string(mustRead(sentinel)) != "private" || string(mustRead(work+"/source")) != "original" {
		t.Fatal("host changed")
	}
	if files, err := os.ReadDir(scratch); err != nil || len(files) != 0 {
		t.Fatalf("scratch not cleaned: %v %v", files, err)
	}
	if err := os.Remove(work + "/.git"); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(b))
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q")
	git("add", "source")
	git("-c", "user.name=Fixture", "-c", "user.email=test@example.test", "commit", "-qm", "initial")
	head := git("rev-parse", "HEAD")
	if err := r.Run(ctx, work, "unsafe-report", Job{Action: "review", Base: head, Head: head}); err != ErrReportRejected {
		t.Fatal("expected a distinct unsafe report outcome", err)
	}
	if _, err := os.Lstat(work + "/temper-pr-report.json"); !os.IsNotExist(err) {
		t.Fatal("unsafe report crossed the boundary", err)
	}
	if err := r.Run(ctx, work, "edit", Job{Action: "remediate", Base: head, Head: head}); err != nil {
		t.Fatal(err)
	}
	if string(mustRead(work+"/source")) != "fixed" || string(mustRead(work+"/temper-pr-report.md")) != "edited" {
		t.Fatal("missing edit")
	}
	if err := os.Remove(work + "/temper-pr-report.md"); err != nil {
		t.Fatal(err)
	}
	if real := os.Getenv("TEMPER_TEST_OMP"); real != "" {
		r.omp = real
		if err := r.Run(ctx, work, "Write fixture report to .temper-output/temper-pr-report.md.", job); err != nil || calls.Load() < 2 {
			t.Fatalf("real OMP failed: %v, broker calls %d", err, calls.Load())
		}
		report, err := os.ReadFile(work + "/temper-pr-report.md")
		if err != nil || strings.TrimSpace(string(report)) != "fixture report" {
			t.Fatalf("real OMP did not return report: %v, calls %d", err, calls.Load())
		}
		t.Logf("real OMP returned fixture report through broker (%d total calls)", calls.Load())
	}
}

// The host-side deadline must kill a wedged worker even when the caller
// context has no deadline and the worker ignores its own --max-time: the
// fake "timeout" worker sleeps a minute, far past the shrunken bound.
func TestLinuxWorkerRunDeadline(t *testing.T) {
	if os.Getenv("TEMPER_TEST_BWRAP") != "1" {
		t.Skip("set TEMPER_TEST_BWRAP=1 on a non-root Linux host with Bubblewrap")
	}
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer up.Close()
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "source"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "pr-comments.json"), []byte(`{"schema_version":1,"comments":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "host-addr"), []byte(up.Listener.Addr().String()), 0600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(dir, "omp")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	r, err := Probe(ctx, up.URL, "spark/fixture")
	if err != nil {
		t.Fatal(err)
	}
	if bin := os.Getenv("TEMPER_TEST_BINARY"); bin != "" {
		r.self = bin
	}
	r.transport = up.Client().Transport.(*http.Transport).Clone()
	restore := workerRunTimeout
	workerRunTimeout = 1500 * time.Millisecond
	defer func() { workerRunTimeout = restore }()
	start := time.Now()
	if err := r.Run(ctx, work, "timeout", Job{Action: "classify"}); err != context.DeadlineExceeded {
		t.Fatal("wedged worker was not bounded by the host deadline", err)
	}
	if elapsed := time.Since(start); elapsed > 15*time.Second {
		t.Fatalf("deadline took %v to reap the wedged worker", elapsed)
	}
}
