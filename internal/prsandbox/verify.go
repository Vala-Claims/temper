package prsandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"time"
)

// Verify runs only the operator's fixed check in a fresh namespace. It has
// neither the worker runtime nor the inference socket and cannot edit source.
func Verify(ctx context.Context, workspace, script string) (string, error) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "arm64" && runtime.GOARCH != "amd64") || os.Geteuid() == 0 || strings.TrimSpace(script) == "" {
		return "", errUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "temper-verify-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if _, err := stage(ctx, workspace, dir, Job{Action: "verify"}); err != nil {
		return "", err
	}
	cmd := sandboxCommand(ctx, nil, "--ro-bind", dir, "/work", "--chdir", "/work", "/bin/bash", "-eu", "-o", "pipefail", "-s")
	cmd.Stdin = strings.NewReader(script)
	var output verificationLog
	cmd.Stdout, cmd.Stderr = &output, &output
	err = cmd.Run()
	if ctx.Err() != nil {
		return output.buf.String(), ctx.Err()
	}
	if err != nil {
		return output.buf.String(), errors.New("isolated verification failed")
	}
	return output.buf.String(), nil
}

type verificationLog struct{ buf bytes.Buffer }

func (b *verificationLog) Write(p []byte) (int, error) {
	_, _ = b.buf.Write(p[:min(len(p), 64<<10-b.buf.Len())])
	return len(p), nil
}
