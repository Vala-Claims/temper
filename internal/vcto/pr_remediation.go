package vcto

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	prRemediationReport = "temper-pr-report.md"
	maxRemediationFiles = 100
)

func filterTemperStatus(status string) string {
	var out []string
	for _, line := range strings.Split(strings.TrimRight(status, "\n"), "\n") {
		if len(line) >= 4 && strings.HasPrefix(strings.TrimSpace(line[3:]), ".temper/") {
			continue
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func worktreeStatus(ctx context.Context, dir string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain=v1").Output()
	if err != nil {
		return "", fmt.Errorf("git status failed")
	}
	return string(out), nil
}

// verifyRemediationWorktree proves the worker changed files only in its
// isolated worktree, left a report, and did not move the pinned head or touch
// the operator checkout. It never commits, pushes or edits anything.
func verifyRemediationWorktree(ctx context.Context, baseRoot, worktree, head, baseBefore string) (outcome string, changed []string, reason string, err error) {
	return verifyWorkerChanges(ctx, baseRoot, worktree, head, baseBefore, nil)
}

func verifyWorkerChanges(ctx context.Context, baseRoot, worktree, head, baseBefore string, conflict *conflictBaseline) (outcome string, changed []string, reason string, err error) {
	baseAfter, err := worktreeStatus(ctx, baseRoot)
	if err != nil {
		return "", nil, "", err
	}
	if filterTemperStatus(baseAfter) != filterTemperStatus(baseBefore) {
		return "failed", nil, "base checkout changed during remediation", nil
	}
	headOut, err := exec.CommandContext(ctx, "git", "-C", worktree, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", nil, "", fmt.Errorf("git head check failed")
	}
	if strings.TrimSpace(string(headOut)) != head {
		return "failed", nil, "worktree head changed; commits are not allowed", nil
	}
	// Use NUL framing: quoting or trimming names could disguise another path.
	// Keep the stock untracked behavior so harness artifacts are not worker edits.
	args := []string{"-C", worktree, "status", "--porcelain=v1", "-z", "--no-renames"}
	if conflict != nil {
		if reason := conflict.check(ctx, worktree); reason != "" {
			return "needs_input", nil, reason, nil
		}
		args = append(args, "--untracked-files=all")
	}
	status, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		return "", nil, "", fmt.Errorf("git status failed: %w", err)
	}
	for _, line := range strings.Split(string(status), "\x00") {
		if len(line) < 4 {
			continue
		}
		code := line[:2]
		if conflict != nil {
			// The index still matches the merge. Only working-tree edits and
			// original conflict paths count against the worker's file limit.
			if code[1] == ' ' && !conflict.paths[line[3:]] {
				continue
			}
		} else if strings.Contains(code, "U") || code == "AA" || code == "DD" {
			return "failed", changed, "merge conflict in worktree", nil
		}
		path := line[3:]
		if path == "" || path == prRemediationReport {
			continue
		}
		changed = append(changed, path)
	}
	if len(changed) > maxRemediationFiles {
		return "failed", changed, fmt.Sprintf("too many changed files (%d > %d)", len(changed), maxRemediationFiles), nil
	}
	if len(changed) == 0 {
		return "needs_input", changed, "no code changes produced", nil
	}
	info, statErr := os.Lstat(filepath.Join(worktree, prRemediationReport))
	if statErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "needs_input", changed, "remediation report missing or empty", nil
	}
	if conflict != nil {
		if err := conflict.stage(ctx, worktree); err != nil {
			return "needs_input", changed, err.Error(), nil
		}
	}
	return "completed", changed, "", nil
}
