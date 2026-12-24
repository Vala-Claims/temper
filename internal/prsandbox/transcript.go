package prsandbox

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	maxTranscript  = 8 << 20
	maxTranscripts = 10
)

// tail keeps the last max bytes written to it. Stdout and stderr share one.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	// Trim in batches so a chatty worker does not copy the buffer per write.
	if len(t.buf) > 2*t.max {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}

func (t *tail) bytes() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf[max(0, len(t.buf)-t.max):]
}

// KeepTranscript returns a bounded buffer for a run in workspace and a function
// that saves it. It is for callers that run a worker outside this package.
func KeepTranscript(workspace, limit string) (io.Writer, func(time.Duration, error)) {
	output := &tail{max: maxTranscript}
	return output, func(elapsed time.Duration, cause error) {
		saveTranscript(workspace, limit, elapsed, cause, output.bytes())
	}
}

// saveTranscript keeps a failed worker's output in .temper/pr-logs, outside the
// worktree, so verification never sees it. The output quotes untrusted PR
// content, so it is private to the operator. Saving is best effort: it must not
// replace the failure being reported.
func saveTranscript(workspace, limit string, elapsed time.Duration, cause error, output []byte) {
	worktrees := filepath.Dir(workspace)
	if filepath.Base(worktrees) != "worktrees" {
		return
	}
	dir := filepath.Join(filepath.Dir(worktrees), "pr-logs")
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	header := fmt.Sprintf("elapsed=%s limit=%s cause=%v\n", elapsed.Round(time.Second), limit, cause)
	if os.WriteFile(filepath.Join(dir, filepath.Base(workspace)+".log"), append([]byte(header), output...), 0600) != nil {
		return
	}
	pruneTranscripts(dir)
}

func pruneTranscripts(dir string) {
	logs, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	modified := func(path string) time.Time {
		info, err := os.Lstat(path)
		if err != nil {
			return time.Time{}
		}
		return info.ModTime()
	}
	slices.SortFunc(logs, func(a, b string) int { return modified(b).Compare(modified(a)) })
	for _, path := range logs[min(len(logs), maxTranscripts):] {
		_ = os.Remove(path)
	}
}
