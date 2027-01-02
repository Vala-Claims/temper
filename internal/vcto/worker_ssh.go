package vcto

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// SSHWorker is the remote half of a WorkerStatus. An empty Host is a
// local worker and every local path stays exactly what it was.
type SSHWorker struct {
	Host           string        // ssh target (user@host or host)
	User           string        // overrides the user part of Host
	RemoteDir      string        // remote repo root, e.g. /home/jc/p/vala
	IdentityFile   string        // path only, never key material
	KnownHostsFile string        // pinned known_hosts; empty uses ~/.ssh/known_hosts
	Runner         Runner        // nil means sshRunner
	RunnerCapture  RunnerCapture // nil means sshRunnerCapture
}

// Remote reports whether this worker runs off the dispatcher host.
func (w SSHWorker) Remote() bool { return strings.TrimSpace(w.Host) != "" }

// Target renders user@host from the fields, leaving Host alone when it
// already carries a user.
func (w SSHWorker) Target() string {
	if w.User == "" || strings.Contains(w.Host, "@") {
		return w.Host
	}
	return w.User + "@" + w.Host
}

// Args builds the shared batch-mode argv: no password, no agent
// forwarding, strict host key checking against the pinned file.
func (w SSHWorker) Args() []string {
	args := []string{"ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "ForwardAgent=no", "-o", "ConnectTimeout=10"}
	if w.KnownHostsFile != "" {
		args = append(args, "-o", "UserKnownHostsFile="+w.KnownHostsFile, "-o", "GlobalKnownHostsFile=/dev/null")
	}
	if w.IdentityFile != "" {
		args = append(args, "-i", w.IdentityFile, "-o", "IdentitiesOnly=yes")
	}
	return append(args, w.Target())
}

// Runner executes one remote command. The default streams through
// ssh; tests substitute a recorder. The dispatcher's ctx is the
// bound: expiry kills the ssh process and the remote session with it.
type Runner func(ctx context.Context, argv []string) error

// remoteShell wraps a remote command with the PATH agent hosts
// actually install into, since non-login ssh sessions skip it.
func remoteShell(remote string) string {
	// Prefer the nvm node (and the toolchain it carries) over the older
	// system node, and the pinned /usr/local/go over any PATH go.
	return "export PATH=$HOME/.local/bin:$HOME/.nvm/versions/node/v26.15.1/bin:/usr/local/go/bin:$PATH; " + remote
}

func sshRunner(ctx context.Context, argv []string) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func (w SSHWorker) Run(ctx context.Context, remote string) error {
	if !w.Remote() {
		return errors.New("local worker: run exec directly")
	}
	runner := w.Runner
	if runner == nil {
		runner = sshRunner
	}
	return runner(ctx, append(w.Args(), remoteShell(remote)))
}

// Git runs a git argv inside RemoteDir on the remote host, quoting the
// arguments for the remote shell.
func (w SSHWorker) Git(ctx context.Context, args ...string) (string, error) {
	quoted := make([]string, 0, len(args))
	for _, a := range args {
		quoted = append(quoted, shellQuote(a))
	}
	remote := fmt.Sprintf("cd %s && git %s", shellQuote(w.RemoteDir), strings.Join(quoted, " "))
	return w.Capture(ctx, remote)
}

// Capture runs a remote command and returns trimmed stdout. It
// bypasses Runner so probes keep their own output handling.
// RunnerCapture is the stdout half of Runner: like Runner, it defaults
// to ssh and tests substitute a recorder.
type RunnerCapture func(ctx context.Context, argv []string) (string, error)

func sshRunnerCapture(ctx context.Context, argv []string) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// Capture runs a remote command and returns trimmed stdout. It uses
// RunnerCapture so mocked transports see probes, checkouts and
// worktrees too.
func (w SSHWorker) Capture(ctx context.Context, remote string) (string, error) {
	if !w.Remote() {
		return "", errors.New("local worker: run exec directly")
	}
	capture := w.RunnerCapture
	if capture == nil {
		capture = sshRunnerCapture
	}
	return capture(ctx, append(w.Args(), remoteShell(remote)))
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// SSHWorkerFor projects the ssh_* fields of a WorkerStatus onto a transport.
func SSHWorkerFor(w WorkerStatus) SSHWorker {
	return SSHWorker{
		Host:           w.SSHHost,
		User:           w.SSHUser,
		RemoteDir:      w.RemoteDir,
		IdentityFile:   w.SSHIdentityFile,
		KnownHostsFile: w.SSHKnownHostsFile,
		Runner:         w.Runner,
		RunnerCapture:  w.RunnerCapture,
	}
}

// probeRemoteHealth checks reachability, the agent binary and disk
// headroom in RemoteDir, in one ssh round trip. A failing check names
// what is missing instead of reporting a bare "unavailable".
func probeRemoteHealth(ctx context.Context, w WorkerStatus, binary string) (string, string) {
	sw := SSHWorkerFor(w)
	probe := fmt.Sprintf("command -v %s >/dev/null && df -k %s | awk 'NR==2{exit ($4 < 1048576)}'", shellQuote(binary), shellQuote(sw.RemoteDir))
	if _, err := sw.Capture(ctx, probe); err != nil {
		return "unavailable", fmt.Sprintf("remote probe failed on %s: %v", sw.Target(), err)
	}
	if _, err := sw.Capture(ctx, "true"); err != nil {
		return "unavailable", fmt.Sprintf("ssh to %s failed: %v", sw.Target(), err)
	}
	return "ready", ""
}

// CheckRemoteToolchain asserts the remote toolchain minimums vala
// needs, returning each missing item by name. Used by
// `temper vcto workers check --host` and the preflight path.
func CheckRemoteToolchain(ctx context.Context, w SSHWorker) []string {
	var missing []string
	for _, tc := range []struct{ name, cmd string }{
		{"go 1.27.5", "go version 2>/dev/null | grep -q 'go1\\.27\\.5'"},
		{"node 26.15.1", "node --version 2>/dev/null | grep -q '^v26\\.15\\.1$'"},
		{"npm 11.21.3", "npm --version 2>/dev/null | grep -q '^11\\.21\\.3$'"},
		{"git", "command -v git >/dev/null"},
		{"gh", "command -v gh >/dev/null"},
		{"gh authenticated", "gh auth status >/dev/null 2>&1"},
	} {
		if _, err := w.Capture(ctx, tc.cmd); err != nil {
			missing = append(missing, tc.name)
		}
	}
	return missing
}

// HostTag returns the log/metric tag for a worker: host=<target> for
// remote workers, "" for local ones.
func (w SSHWorker) HostTag() string {
	if !w.Remote() {
		return ""
	}
	return "host=" + w.Target()
}

// remoteBinaryOr is remoteBinary with a safe fallback for probe naming.
func remoteBinaryOr(agentName string) string {
	if b, ok := remoteBinary(agentName); ok {
		return b
	}
	return agentName
}

// remoteBuildCommand renders an adapter's Execute argv for the remote
// shell, exactly as the local build would run it: binary, flags, then
// the goal. Codex reads the goal on stdin, so it is piped.
func remoteBuildCommand(w SSHWorker, model, goal, agentName string) string {
	bin, _ := remoteBinary(agentName)
	q := shellQuote
	switch agentName {
	case "claude-code":
		return fmt.Sprintf("cd %s && %s --print --output-format json --safe-mode --permission-mode acceptEdits --settings %s --strict-mcp-config --mcp-config %s --tools Bash,Read,Edit,Write,Glob,Grep --model %s -- %s",
			q(w.RemoteDir), q(bin), q(`{"sandbox":{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false}}`), q(`{"mcpServers":{}}`), q(model), q(goal))
	case "codex":
		return fmt.Sprintf("cd %s && printf %%s %s | %s exec --ignore-user-config --json --sandbox workspace-write --model %s -c %s -c %s -c %s -c %s -c %s -- -",
			q(w.RemoteDir), q(goal), q(bin), q(model), q(`model_provider="openai"`), q(`forced_login_method="chatgpt"`), q(`approval_policy="never"`), q("sandbox_workspace_write.network_access=false"), q("features.codex_hooks=false"))
	case "cursor":
		return fmt.Sprintf("cd %s && %s --print --output-format json --sandbox enabled --workspace %s --model %s -- %s", q(w.RemoteDir), q(bin), q(w.RemoteDir), q(model), q(goal))
	case "muse":
		return fmt.Sprintf("cd %s && %s exec --provider meta --model %s --workspace %s --worktree=off --json --approval-mode on-request --sandbox-network restricted --disable-web-tools --disable-reminders --disable-request-user-input --no-foreign-personal-context --max-model-steps 24 -- %s", q(w.RemoteDir), q(bin), q(model), q(w.RemoteDir), q(goal))
	case "opencode":
		return fmt.Sprintf("cd %s && %s run --format json --auto --model %s %s", q(w.RemoteDir), q(bin), q(model), q(goal))
	case "omp":
		return fmt.Sprintf("cd %s && %s --print --mode json --model %s --cwd %s %s", q(w.RemoteDir), q(bin), q(model), q(w.RemoteDir), q(goal))
	}
	return fmt.Sprintf("cd %s && %s --model %s %s", q(w.RemoteDir), q(bin), q(model), q(goal))
}

// prepareRemoteWorktree mirrors workspace.PrepareBranch: an isolated
// worktree on a fresh temper/<id> branch, created remotely.
func prepareRemoteWorktree(ctx context.Context, w SSHWorker, runID, base string) (string, error) {
	dest := w.RemoteDir + "/.temper/worktrees/" + runID
	if _, err := w.Capture(ctx, "test -d "+shellQuote(dest)); err == nil {
		return dest, nil
	}
	branch := "temper/" + runID
	if _, err := w.Git(ctx, "worktree", "add", "-b", branch, dest, base); err != nil {
		if _, err2 := w.Git(ctx, "worktree", "add", dest, base); err2 != nil {
			return "", fmt.Errorf("remote worktree: %v / %v", err, err2)
		}
	}
	return dest, nil
}
