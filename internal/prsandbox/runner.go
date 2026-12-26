package prsandbox

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const bwrap = "/usr/bin/bwrap"

var (
	modelID        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)
	errUnavailable = errors.New("PR isolation unavailable: require Linux Bubblewrap, user namespaces and OMP")
	errFailed      = errors.New("isolated PR worker failed")
)

// Runner is constructed only after verifying the worker runtime and policy.
type Runner struct {
	origin, model, omp, self string
	transport                *http.Transport
}

// Probe checks the actual namespace and executable before taking a claim.
// The origin is operator-controlled; paths, credentials and queries are not allowed.
func Probe(ctx context.Context, origin, model string) (*Runner, error) {
	u, err := url.Parse(origin)
	id, ok := strings.CutPrefix(model, "spark/")
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host || !ok || !modelID.MatchString(id) {
		return nil, errors.New("PR isolation requires spark_origin (HTTPS origin only) and exact spark/MODEL")
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "arm64" && runtime.GOARCH != "amd64") || os.Geteuid() == 0 {
		return nil, errUnavailable
	}
	omp, err := exec.LookPath("omp")
	if err != nil || !filepath.IsAbs(omp) {
		return nil, errUnavailable
	}
	self, err := os.Executable()
	if err != nil {
		return nil, errUnavailable
	}
	r := &Runner{origin: origin, model: id, omp: omp, self: self, transport: &http.Transport{DisableKeepAlives: true, MaxConnsPerHost: 4}}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := r.command(check, "--tmpfs", "/work", "--chdir", "/work", "/bin/omp", "--version")
	if cmd.Run() != nil {
		return nil, errUnavailable
	}
	return r, nil
}

func (r *Runner) command(ctx context.Context, extra ...string) *exec.Cmd {
	return sandboxCommand(ctx, r, extra...)
}

func sandboxCommand(ctx context.Context, r *Runner, extra ...string) *exec.Cmd {
	args := []string{"--unshare-user", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-net", "--disable-userns", "--new-session", "--die-with-parent", "--cap-drop", "ALL",
		"--clearenv", "--setenv", "PATH", "/bin", "--setenv", "HOME", "/home/worker", "--setenv", "USER", "worker", "--setenv", "LANG", "C.UTF-8",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--tmpfs", "/home/worker",
		"--symlink", "bash", "/bin/sh"}
	if r != nil {
		args = append(args, "--ro-bind", r.omp, "/bin/omp", "--ro-bind", r.self, bridgePath)
	}
	// Mount only the runtime libraries for the supported Debian workers, not
	// /usr/lib (which also contains executable helpers and other host data).
	lib, loader := "/lib/aarch64-linux-gnu/", "/lib/ld-linux-aarch64.so.1"
	if runtime.GOARCH == "amd64" {
		lib, loader = "/lib/x86_64-linux-gnu/", "/lib64/ld-linux-x86-64.so.2"
	}
	args = append(args, "--ro-bind", loader, loader)
	for _, name := range []string{"libc.so.6", "libpthread.so.0", "libdl.so.2", "libm.so.6", "libtinfo.so.6", "libpcre2-8.so.0", "libselinux.so.1", "libcap.so.2", "libacl.so.1"} {
		args = append(args, "--ro-bind", lib+name, lib+name)
	}
	for _, tool := range []string{"bash", "cat", "ls", "grep", "head", "tail", "wc", "sort", "find", "sed", "sleep"} {
		args = append(args, "--ro-bind", "/usr/bin/"+tool, "/bin/"+tool)
	}
	cmd := exec.CommandContext(ctx, bwrap, append(args, extra...)...)
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.WaitDelay = 3 * time.Second
	return cmd
}

// Keep the OMP print-mode completion signal. Only a bounded tail of the
// transcript is buffered, and it is saved only when the run fails.
type outputSeen bool

func (s *outputSeen) Write(p []byte) (int, error) {
	if len(bytes.TrimSpace(p)) > 0 {
		*s = true
	}
	return len(p), nil
}

// workerRunTimeout bounds the whole host-side sandbox run: the worker's own
// --max-time (workerMaxTime) plus grace for staging, broker drain and
// collection. The OMP turn bound alone is not sufficient host-side: a wedged
// Bubblewrap/OMP process that ignores it would otherwise block the dispatch
// pass — and its capacity leases — until the service manager kills the pass.
// The deadline kills the sandboxed process via CommandContext and surfaces
// as context.DeadlineExceeded so callers release capacity immediately.
var workerRunTimeout = 20 * time.Minute

// Run stages a private source tree, starts a single inference broker and
// imports results only after Bubblewrap has reaped the namespace.
func (r *Runner) Run(ctx context.Context, workspace, goal string, job Job) (err error) {
	if r == nil || r.self == "" {
		return errUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, workerRunTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "temper-pr-")
	if err != nil {
		return errFailed
	}
	defer os.RemoveAll(dir)
	src, out, sock := filepath.Join(dir, "src"), filepath.Join(dir, "out"), filepath.Join(dir, "spark.sock")
	if os.Mkdir(src, 0700) != nil || os.Mkdir(out, 0700) != nil {
		return errFailed
	}
	before, err := stage(ctx, workspace, src, job)
	if err != nil {
		return errors.New("cannot stage isolated PR source or pinned diff")
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return errFailed
	}
	srv := &http.Server{Handler: broker(r.origin, r.model, r.transport), ReadTimeout: 30 * time.Second, WriteTimeout: 11 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return ctx }}
	defer ln.Close()
	defer srv.Close()
	go srv.Serve(ln)
	mount := "--ro-bind"
	edit := job.Action == "remediate" || job.Action == "conflict"
	if edit {
		mount = "--bind"
	}
	cmd := r.command(ctx, mount, src, "/work", "--bind", out, "/work/"+outputDir, "--ro-bind", sock, "/spark.sock", "--chdir", "/work", bridgePath, job.Action, r.model, goal)
	var seen outputSeen
	transcript := &tail{max: maxTranscript}
	cmd.Stdout = io.MultiWriter(&seen, transcript)
	cmd.Stderr = transcript
	start := time.Now()
	var cause error
	defer func() {
		if err != nil {
			if cause == nil {
				cause = err
			}
			saveTranscript(workspace, workerMaxTime, time.Since(start), cause, transcript.bytes())
		}
	}()
	if cause = cmd.Run(); cause != nil || !seen {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errFailed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if cause = collect(workspace, src, out, before, edit); cause != nil {
		if errors.Is(cause, ErrReportRejected) {
			return ErrReportRejected
		}
		return errors.New("isolated PR output rejected")
	}
	return nil
}
