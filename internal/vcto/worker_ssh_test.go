package vcto

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/store"
)

func TestSSHWorkerArgsBatchMode(t *testing.T) {
	w := SSHWorker{Host: "worker-1.example.net", User: "jc", RemoteDir: "/tmp/repo",
		IdentityFile: "/tmp/id", KnownHostsFile: "/tmp/known_hosts"}
	args := w.Args()
	want := "ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o ForwardAgent=no -o ConnectTimeout=10 -o UserKnownHostsFile=/tmp/known_hosts -o GlobalKnownHostsFile=/dev/null -i /tmp/id -o IdentitiesOnly=yes jc@worker-1.example.net"
	if got := join(args); got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if !w.Remote() || (SSHWorker{}).Remote() {
		t.Fatal("Remote must track Host only")
	}
	if got := (SSHWorker{Host: "jc@worker-1"}).Target(); got != "jc@worker-1" {
		t.Fatalf("Target %q", got)
	}
}

func TestSSHWorkerForDecodesLocalUnchanged(t *testing.T) {
	w := WorkerStatus{ID: "local"}
	if SSHWorkerFor(w).Remote() {
		t.Fatal("local worker decoded as remote")
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("a'b"); got != `'a'\''b'` {
		t.Fatalf("%q", got)
	}
}

func TestProbeRemoteHealthBinaryMap(t *testing.T) {
	if _, ok := remoteBinary("opencode"); !ok {
		t.Fatal("opencode")
	}
	if _, ok := remoteBinary("nope"); ok {
		t.Fatal("nope")
	}
}

func join(a []string) string {
	out := ""
	for _, s := range a {
		if out != "" {
			out += " "
		}
		out += s
	}
	return out
}

func TestSSHWorkerHostTag(t *testing.T) {
	// Remote journal entries carry host=<target>; local ones carry no tag.
	w := SSHWorker{Host: "worker-1"}
	if got := w.Target(); got != "worker-1" {
		t.Fatalf("%q", got)
	}
	if got := w.HostTag(); got != "host=worker-1" {
		t.Fatalf("%q", got)
	}
	if got := (SSHWorker{}).HostTag(); got != "" {
		t.Fatalf("local tag %q", got)
	}
}

func TestRemoteBuildCommandQuoting(t *testing.T) {
	w := SSHWorker{RemoteDir: "/tmp/repo"}
	if got, want := remoteBuildCommand(w, "m1", "fix 'it'", "opencode"), `cd '/tmp/repo' && 'opencode' run --format json --auto --model 'm1' 'fix '\''it'\'''`; got != want {
		t.Fatalf("%q != %q", got, want)
	}
}

func TestLaunchDispatchSelectsWorker(t *testing.T) {
	// launchDispatch requires a matching worker before any checkout;
	// an unknown worker ID fails before dispatchCheckout runs.
	_, err := LaunchDispatch(context.Background(), nil, config.Defaults(), strings.NewReader("{}"), DispatchQuota{}, "", "j1", "ghost", "m1", "goal", false)
	if err == nil {
		t.Fatal("unknown worker launched")
	}
}

func TestSSHWorkerRunUsesRunnerAndHostTag(t *testing.T) {
	var got []string
	w := SSHWorker{Host: "worker-1", User: "user", RemoteDir: "/tmp/repo",
		Runner: func(_ context.Context, argv []string) error { got = argv; return nil }}
	if err := w.Run(context.Background(), "true"); err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || got[0] != "ssh" || !strings.HasSuffix(got[len(got)-1], "; true") || got[len(got)-2] != "user@worker-1" {
		t.Fatalf("argv %v", got)
	}
	if tag := w.HostTag(); tag != "host=user@worker-1" {
		t.Fatalf("%q", tag)
	}
}

func TestRemoteBuildCommandsClaudeCodex(t *testing.T) {
	w := SSHWorker{RemoteDir: "/tmp/repo"}
	claude := remoteBuildCommand(w, "m1", "fix it", "claude-code")
	for _, want := range []string{"--print", "--permission-mode acceptEdits", "--model 'm1'", "-- 'fix it'", "cd '/tmp/repo'"} {
		if !strings.Contains(claude, want) {
			t.Fatalf("claude argv missing %q: %s", want, claude)
		}
	}
	codex := remoteBuildCommand(w, "m1", "fix it", "codex")
	for _, want := range []string{"exec", "--sandbox workspace-write", `forced_login_method="chatgpt"`, "printf %s 'fix it' | 'codex'"} {
		if !strings.Contains(codex, want) {
			t.Fatalf("codex argv missing %q: %s", want, codex)
		}
	}
}

func TestSSHWorkerRunWrapsPATH(t *testing.T) {
	var got string
	w := SSHWorker{Host: "worker-1", RemoteDir: "/tmp/repo", Runner: func(_ context.Context, argv []string) error {
		got = argv[len(argv)-1]
		return nil
	}}
	if err := w.Run(context.Background(), "go version"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "export PATH=$HOME/.local/bin:$HOME/.nvm/versions/node/v26.15.1/bin:/usr/local/go/bin:$PATH; go version") {
		t.Fatalf("%q", got)
	}
}

// TestRemoteLaunchJournalsOnDispatcher drives the remote branch of
// launchDispatch end to end with a mocked transport: probe, checkout
// and worktree creation answer from RunnerCapture, the build runs
// through Runner, and the completed run row must land in the
// dispatcher's own store under the local root — never under the
// remote RemoteDir.
func TestRemoteLaunchJournalsOnDispatcher(t *testing.T) {
	const (
		head     = "0123456789abcdef0123456789abcdef01234567"
		repo     = "demo/api"
		remote   = "/home/jc/p/api"
		goal     = "fix the thing"
		remoteID = "remote-worker"
	)
	ctx := t.Context()
	dispatcher := t.TempDir() // local root: no git needed, transport is mocked
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })

	var captures, runs []string
	capture := func(_ context.Context, argv []string) (string, error) {
		captures = append(captures, strings.Join(argv, " "))
		switch cmd := argv[len(argv)-1]; {
		case strings.Contains(cmd, "rev-parse") && strings.Contains(cmd, "show-toplevel"):
			return remote, nil
		case strings.Contains(cmd, "get-url") && strings.Contains(cmd, "origin"):
			return "https://github.com/" + repo + ".git", nil
		case strings.Contains(cmd, "--verify"):
			return head, nil
		case strings.Contains(cmd, "test -d"):
			return "", errNotDir // force the worktree-add path
		case strings.Contains(cmd, "'worktree'") && strings.Contains(cmd, "'add'"):
			return "", nil
		case strings.Contains(cmd, "command -v"):
			return "", nil // probe's binary + disk check
		case strings.HasSuffix(cmd, "; true"):
			return "", nil // probe's bare ssh round trip
		default:
			return "", errUnknownCapture
		}
	}
	runner := func(_ context.Context, argv []string) error {
		runs = append(runs, strings.Join(argv, " "))
		return nil
	}
	worker := WorkerStatus{
		ID: remoteID, Identity: "remote", Agent: "opencode", Provider: "opencode",
		HermesQuotaKey: "opencode", Repos: []string{repo}, Roles: []string{"build"},
		Health: "ready", ObservedAt: time.Now().UTC(), ValidForSeconds: 120, Capacity: 1,
		SSHHost: "worker-1.example.net", SSHUser: "jc", RemoteDir: remote,
		Runner: runner, RunnerCapture: capture,
	}
	// Runners are function fields, so the input is built in Go, not JSON.
	result, err := launchDispatch(ctx, ledger, config.Defaults(), dispatchInput{
		Request: DispatchRequest{Repo: repo, Role: "build"},
		Workers: []WorkerStatus{worker},
	}, DispatchQuota{}, dispatcher, "job-remote-1", remoteID, "test-model", goal, false, nil)
	if err != nil {
		t.Fatalf("LaunchDispatch: %v (captures=%v runs=%v)", err, captures, runs)
	}
	if result.State != run.StateCompleted || result.RunID != "job-remote-1" {
		t.Fatalf("result %+v", result)
	}
	// Every git/probe round trip went through the mocked ssh transport.
	for _, want := range []string{"'rev-parse' '--show-toplevel'", "'get-url' 'origin'", "'rev-parse' '--verify'"} {
		if !strings.Contains(strings.Join(captures, "\n"), want) {
			t.Fatalf("capture missing %q: %v", want, captures)
		}
	}
	// The build ran remotely, in the prepared worktree, through Runner.
	wantDest := remote + "/.temper/worktrees/job-remote-1"
	if len(runs) != 1 || !strings.Contains(runs[0], "cd '"+wantDest+"'") || !strings.Contains(runs[0], "'opencode' run --format json --auto --model 'test-model'") || !strings.Contains(runs[0], "jc@worker-1.example.net") {
		t.Fatalf("runs %v", runs)
	}
	// The run row lives in the dispatcher's store under the local root.
	st, err := store.Open(filepath.Join(dispatcher, ".temper", "temper.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := st.GetRun(ctx, "job-remote-1")
	if err != nil {
		t.Fatalf("dispatcher store has no run: %v", err)
	}
	if got.State != run.StateCompleted || got.Workspace != wantDest || got.Agent != "opencode" || got.Goal != goal {
		t.Fatalf("run %+v", got)
	}
	// And nothing was journaled at the remote path.
	if _, err := os.Stat(filepath.Join(remote, ".temper")); err == nil {
		t.Fatal("run journaled under remote dir")
	}
}

// TestRemoteLaunchRunnerErrorJournalsFailed drives launchDispatch with a
// Runner that fails: the run row must land as failed (not executing)
// in the dispatcher's store and the ledger reservation must finish.
func TestRemoteLaunchRunnerErrorJournalsFailed(t *testing.T) {
	const (
		head     = "0123456789abcdef0123456789abcdef01234567"
		repo     = "demo/api"
		remote   = "/home/jc/p/api"
		remoteID = "remote-worker"
	)
	ctx := t.Context()
	dispatcher := t.TempDir()
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	capture := func(_ context.Context, argv []string) (string, error) {
		switch cmd := argv[len(argv)-1]; {
		case strings.Contains(cmd, "show-toplevel"):
			return remote, nil
		case strings.Contains(cmd, "get-url"):
			return "https://github.com/" + repo + ".git", nil
		case strings.Contains(cmd, "--verify"):
			return head, nil
		case strings.Contains(cmd, "test -d"):
			return "", errNotDir
		case strings.Contains(cmd, "'worktree'") && strings.Contains(cmd, "'add'"):
			return "", nil
		case strings.Contains(cmd, "command -v"), strings.HasSuffix(cmd, "; true"):
			return "", nil
		default:
			return "", errUnknownCapture
		}
	}
	runner := func(_ context.Context, _ []string) error { return errString("remote exit 1") }
	worker := WorkerStatus{
		ID: remoteID, Identity: "remote", Agent: "opencode", Provider: "opencode",
		HermesQuotaKey: "opencode", Repos: []string{repo}, Roles: []string{"build"},
		Health: "ready", ObservedAt: time.Now().UTC(), ValidForSeconds: 120, Capacity: 1,
		SSHHost: "worker-1.example.net", SSHUser: "jc", RemoteDir: remote,
		Runner: runner, RunnerCapture: capture,
	}
	result, err := launchDispatch(ctx, ledger, config.Defaults(), dispatchInput{
		Request: DispatchRequest{Repo: repo, Role: "build"},
		Workers: []WorkerStatus{worker},
	}, DispatchQuota{}, dispatcher, "job-remote-fail", remoteID, "test-model", "fix it", false, nil)
	if err == nil {
		t.Fatal("failing Runner launched successfully")
	}
	if result.State != run.StateFailed || result.RunID != "job-remote-fail" {
		t.Fatalf("result %+v", result)
	}
	st, err := store.Open(filepath.Join(dispatcher, ".temper", "temper.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := st.GetRun(ctx, "job-remote-fail")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != run.StateFailed {
		t.Fatalf("journaled state %q, want failed", got.State)
	}
	var outcome string
	if err := ledger.db.QueryRowContext(ctx, `SELECT outcome FROM action_journal WHERE scope=? AND action_key=? AND owner=?`, dispatchJournalScope, dispatchJobKey(DispatchRequest{Repo: repo, Role: "build"}, "job-remote-fail"), remoteID).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != "failed:job-remote-fail" {
		t.Fatalf("ledger outcome %q, want failed:job-remote-fail", outcome)
	}
}

var (
	errNotDir         = errString("not a directory")
	errUnknownCapture = errString("unknown capture")
)

type errString string

func (e errString) Error() string { return string(e) }
