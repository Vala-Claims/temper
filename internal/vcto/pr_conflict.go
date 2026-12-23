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

// surfaceConflict merges base into the isolated worktree so a real merge
// conflict is materialized as conflict markers and MERGE_HEAD before the worker
// runs. Surfacing a conflict is the goal, not a failure: it returns nil when the
// merge is clean or when conflicts are left for the worker to resolve. It
// returns an error only when the merge cannot be attempted at all (for example
// the base object is unavailable), which would otherwise let a worker inspect a
// clean tree and wrongly report "no conflicts" for a DIRTY pull request.
func surfaceConflict(ctx context.Context, worktree, base string) error {
	if !gitHubHead.MatchString(base) {
		return fmt.Errorf("conflict surface requires a canonical base OID, got %q", base)
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", worktree, "cat-file", "-e", base+"^{commit}").CombinedOutput(); err != nil {
		return fmt.Errorf("base %s is unavailable in the checkout: %v: %s", base, err, strings.TrimSpace(string(out)))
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
		tab := strings.Index(rec, "\t")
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
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, conflictMarkerOpen) || strings.HasPrefix(line, conflictMarkerClose) {
			return true
		}
	}
	return false
}