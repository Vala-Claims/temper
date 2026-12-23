package vcto

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Git conflict markers. The opening and closing markers are distinctive enough
// to scan for at the start of a line; the middle marker (=======) can appear
// legitimately in content and is deliberately not checked.
const (
	conflictMarkerOpen  = "<<<<<<<"
	conflictMarkerClose = ">>>>>>>"
)

// surfaceConflict merges the live base branch into the isolated worktree so a
// real merge conflict is materialized as conflict markers and MERGE_HEAD before
// the worker runs. The base branch is fetched first because the API's
// baseRefOid can lag far behind the base branch (observed 41 commits stale on a
// real PR), and merging a stale ancestor is a no-op that surfaces nothing.
// Surfacing a conflict is the goal, not a failure: it returns nil when the merge
// is clean or when conflicts are left for the worker to resolve. It returns an
// error only when the base cannot be fetched or merged at all, which would
// otherwise let a worker inspect a clean PR-head tree and wrongly report "no
// conflicts" for a DIRTY pull request.
func surfaceConflict(ctx context.Context, worktree, baseBranch string) error {
	if strings.TrimSpace(baseBranch) == "" {
		return fmt.Errorf("conflict surface requires a base branch")
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", worktree, "fetch", "--no-tags", "origin", baseBranch).CombinedOutput(); err != nil {
		return fmt.Errorf("cannot fetch base branch %q: %v: %s", baseBranch, err, strings.TrimSpace(string(out)))
	}
	tipOut, err := exec.CommandContext(ctx, "git", "-C", worktree, "rev-parse", "FETCH_HEAD^{commit}").Output()
	if err != nil {
		return fmt.Errorf("cannot resolve fetched base %q: %w", baseBranch, err)
	}
	base := strings.TrimSpace(string(tipOut))
	if !gitHubHead.MatchString(base) {
		return fmt.Errorf("fetched base %q is not a canonical OID", base)
	}
	// --no-commit stages the merge without committing; --no-ff keeps the merge
	// explicit. A conflict leaves markers plus MERGE_HEAD and a non-zero exit,
	// which is the expected outcome here, not an error.
	mergeOut, mergeErr := exec.CommandContext(ctx, "git", "-C", worktree, "merge", "--no-commit", "--no-ff", base).CombinedOutput()
	if mergeErr == nil {
		return nil // clean merge; nothing to resolve
	}
	if conflictMergeInProgress(ctx, worktree) {
		return nil // conflicts surfaced; the worker resolves them
	}
	return fmt.Errorf("cannot merge base %s into the worktree: %v: %s", base, mergeErr, strings.TrimSpace(string(mergeOut)))
}

// conflictMergeInProgress reports whether git left a merge in progress
// (MERGE_HEAD present), which happens when a merge hits conflicts.
func conflictMergeInProgress(ctx context.Context, worktree string) bool {
	return exec.CommandContext(ctx, "git", "-C", worktree, "rev-parse", "-q", "--verify", "MERGE_HEAD").Run() == nil
}

// conflictUnresolvedFiles returns the conflicted paths whose working-tree
// content still carries conflict markers after the worker ran. A worker
// resolves a conflict by editing the file; when the markers are gone the
// resolution is complete. Files git still tracks as unmerged but whose content
// is clean (the worker edited them without staging) are not reported.
func conflictUnresolvedFiles(ctx context.Context, worktree string) ([]string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", worktree, "ls-files", "-u", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("cannot list unmerged files: %w", err)
	}
	seen := make(map[string]bool)
	var unresolved []string
	for _, rec := range strings.Split(string(out), "\x00") {
		tab := strings.IndexByte(rec, '	')
		if tab < 0 || tab == len(rec)-1 {
			continue
		}
		path := rec[tab+1:]
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		if fileHasConflictMarkers(filepath.Join(worktree, path)) {
			unresolved = append(unresolved, path)
		}
	}
	return unresolved, nil
}

// fileHasConflictMarkers reports whether a file's content contains an
// unresolved git conflict marker at the start of any line. A missing or
// unreadable file (for example one the worker deleted) is not a marker source.
func fileHasConflictMarkers(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return hasConflictMarkers(data)
}

func hasConflictMarkers(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, conflictMarkerOpen) || strings.HasPrefix(line, conflictMarkerClose) {
			return true
		}
	}
	return false
}
