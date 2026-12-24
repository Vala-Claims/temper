package prsandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTranscript(t *testing.T) {
	output := &tail{max: 8}
	for _, chunk := range []string{"discarded-", "discarded-", "last", "tail"} {
		_, _ = output.Write([]byte(chunk))
	}
	if got := string(output.bytes()); got != "lasttail" {
		t.Fatalf("tail = %q", got)
	}

	root := t.TempDir()
	logs := filepath.Join(root, "pr-logs")
	for i := range maxTranscripts + 2 {
		name := fmt.Sprintf("run-%02d", i)
		saveTranscript(filepath.Join(root, "worktrees", name), workerMaxTime, 15*time.Minute, errors.New("exit status 1"), output.bytes())
		// Distinct, ordered mtimes independent of filesystem resolution.
		at := time.Now().Add(time.Duration(i-20) * time.Minute)
		if err := os.Chtimes(filepath.Join(logs, name+".log"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	saveTranscript(filepath.Join(root, "worktrees", "newest"), "1s", time.Second, nil, nil)
	files, err := os.ReadDir(logs)
	if err != nil || len(files) != maxTranscripts {
		t.Fatalf("kept %d logs: %v", len(files), err)
	}
	if _, err := os.Stat(filepath.Join(logs, "run-00.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("oldest log was not pruned")
	}
	path := filepath.Join(logs, "run-11.log")
	data, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(data), "elapsed=15m0s limit=15m cause=exit status 1\n") || !strings.HasSuffix(string(data), "lasttail") {
		t.Fatalf("log = %q: %v", data, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("log must be private", err)
	}

	other := t.TempDir()
	saveTranscript(filepath.Join(other, "elsewhere", "run"), "1s", time.Second, nil, nil)
	if files, _ := os.ReadDir(other); len(files) != 0 {
		t.Fatal("wrote outside a worktrees layout")
	}
}
