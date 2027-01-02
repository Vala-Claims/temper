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
	Host           string // ssh target (user@host or host)
	User           string // overrides the user part of Host
	RemoteDir      string // remote repo root, e.g. /home/jc/p/vala
	IdentityFile   string // path only, never key material
	KnownHostsFile string // pinned known_hosts; empty uses ~/.ssh/known_hosts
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

// Run executes one remote command, streaming the local process's
// stdin/stdout/stderr through ssh. The dispatcher's ctx is the bound:
// expiry kills the ssh process and the remote session with it.
func (w SSHWorker) Run(ctx context.Context, remote string) error {
	if !w.Remote() {
		return errors.New("local worker: run exec directly")
	}
	cmd := exec.CommandContext(ctx, w.Args()[0], append(w.Args()[1:], remote)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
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

// Capture runs a remote command and returns trimmed stdout.
func (w SSHWorker) Capture(ctx context.Context, remote string) (string, error) {
	if !w.Remote() {
		return "", errors.New("local worker: run exec directly")
	}
	cmd := exec.CommandContext(ctx, w.Args()[0], append(w.Args()[1:], remote)...)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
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

// remoteBuildCommand renders the adapter's non-interactive invocation
// for the remote shell: binary, then model and goal, quoted. The
// adapter resolves on the remote host; the dispatcher never assumes
// its local binary layout.
func remoteBuildCommand(w SSHWorker, model, goal, agentName string) string {
	bin, _ := remoteBinary(agentName)
	return fmt.Sprintf("cd %s && %s --model %s %s", shellQuote(w.RemoteDir), shellQuote(bin), shellQuote(model), shellQuote(goal))
}
