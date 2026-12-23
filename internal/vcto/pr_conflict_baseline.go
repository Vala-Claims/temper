package vcto

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Keep the logical index, not its stat cache, which git status can refresh.
type conflictBaseline struct {
	index string
	paths map[string]bool
}

func conflictIndex(ctx context.Context, dir string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "--stage", "-z").Output()
	return string(out), err
}

func captureConflict(ctx context.Context, dir string) (*conflictBaseline, error) {
	index, err := conflictIndex(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("snapshot merge index: %w", err)
	}
	b := &conflictBaseline{index: index, paths: make(map[string]bool)}
	for _, entry := range strings.Split(index, "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		if ok && !strings.HasSuffix(meta, " 0") {
			b.paths[path] = true
		}
	}
	// Binary and modify/delete conflicts may have no markers to begin with.
	// Never interpret an untouched side of such a conflict as a resolution.
	if reason := b.checkFiles(dir, true); reason != "" {
		b.paths = nil
	}
	return b, nil
}

func (b *conflictBaseline) checkFiles(dir string, before bool) string {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "cannot open conflict worktree"
	}
	defer root.Close()
	for path := range b.paths {
		info, err := root.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || path == prRemediationReport {
			return "unsupported conflict path: " + path
		}
		data, err := root.ReadFile(path)
		if err != nil || len(data) == 0 || strings.IndexByte(string(data), 0) >= 0 {
			return "cannot verify text resolution: " + path
		}
		if hasConflictMarkers(data) != before {
			return "conflict marker check failed: " + path
		}
	}
	return ""
}

func (b *conflictBaseline) check(ctx context.Context, dir string) string {
	if len(b.paths) == 0 || !conflictMergeInProgress(ctx, dir) {
		return "no verifiable text conflict in progress"
	}
	index, err := conflictIndex(ctx, dir)
	if err != nil || index != b.index {
		return "merge index changed during worker run"
	}
	return b.checkFiles(dir, false)
}

func (b *conflictBaseline) stage(ctx context.Context, dir string) error {
	args := []string{"-C", dir, "--literal-pathspecs", "add", "--"}
	for path := range b.paths {
		args = append(args, path)
	}
	if err := exec.CommandContext(ctx, "git", args...).Run(); err != nil {
		return fmt.Errorf("stage conflict resolutions: %w", err)
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "-u", "-z").Output()
	if err != nil || len(out) != 0 {
		return fmt.Errorf("cannot confirm clean merge index")
	}
	return nil
}
