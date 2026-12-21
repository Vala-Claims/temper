package prsandbox

import (
	"bufio"
	"context"
	"io/fs"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Location is a new-side line in the diff supplied to a review worker.
type Location struct {
	Path string
	Line int
}

// Use the same revision range, path exclusions and patch format for staging
// and validation. Never parse a diff returned by the worker.
func (j Job) diff(ctx context.Context, workspace string) *exec.Cmd {
	rev := j.Base + "..." + j.Head
	if j.Action == "incremental" {
		rev = j.Previous + ".." + j.Head
	}
	return exec.CommandContext(ctx, "git", "-C", workspace, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-relative", "--submodule=short", "--src-prefix=a/", "--dst-prefix=b/", rev, "--", ":(exclude,glob)**/.env", ":(exclude,glob)**/.env.*", ":(exclude,glob)**/.temper/**", ":(exclude,glob)**/.omp/**")
}

func (l Location) safe(ctx context.Context, root, head string) bool {
	if l.Line < 1 || len(l.Path) > 4096 || !fs.ValidPath(l.Path) || strings.ContainsAny(l.Path, "\\\x00\r\n\t") || !filepath.IsLocal(l.Path) || head == "" {
		return false
	}
	for _, part := range strings.Split(l.Path, "/") {
		if excluded(part) || part == diffName || part == outputDir {
			return false
		}
	}
	// Validate against the pinned PR head tree, not the operator checkout
	// working tree: PR-added files do not exist on the operator branch.
	cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-tree", "-z", head, "--", l.Path)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	entries := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(entries) != 1 {
		return false
	}
	meta, name, ok := strings.Cut(entries[0], "\t")
	if !ok || name != l.Path {
		return false
	}
	fields := strings.Fields(meta)
	if len(fields) != 3 || fields[1] != "blob" {
		return false
	}
	return fields[0] == "100644" || fields[0] == "100755"
}

var hunkHeader = regexp.MustCompile(`^@@ -[0-9]+(,[0-9]+)? \+([0-9]+)(,[0-9]+)? @@`)

// ReviewLocations checks the entire pinned diff, retaining only the requested
// positions. An unavailable diff is not evidence for a clean review either.
func (j Job) ReviewLocations(ctx context.Context, workspace string, locations []Location) bool {
	if j.Head == "" || (j.Action != "review" && j.Action != "incremental") ||
		(j.Action == "review" && j.Base == "") || (j.Action == "incremental" && j.Previous == "") {
		return false
	}
	pending := make(map[Location]bool)
	for _, loc := range locations {
		if !loc.safe(ctx, workspace, j.Head) {
			return false
		}
		pending[loc] = true
	}
	cmd := j.diff(ctx, workspace)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	s := bufio.NewScanner(out)
	s.Buffer(nil, 8<<20)
	var path string
	var line int
	for s.Scan() {
		text := s.Text()
		switch {
		case strings.HasPrefix(text, "diff --git "):
			path, line = "", 0
		case line == 0 && strings.HasPrefix(text, "+++ "):
			// Git quotes non-ASCII names and appends a tab to some names
			// containing spaces. Inside a hunk, +++ is just added text.
			name := strings.TrimSuffix(text[4:], "\t")
			if strings.HasPrefix(name, `"`) {
				name, _ = strconv.Unquote(name)
			}
			if strings.HasPrefix(name, "b/") {
				path = name[2:]
			}
		case strings.HasPrefix(text, "@@ "):
			line = 0
			if m := hunkHeader.FindStringSubmatch(text); m != nil {
				line, _ = strconv.Atoi(m[2])
			}
		case line > 0 && strings.HasPrefix(text, "+"):
			delete(pending, Location{path, line})
			line++
		case line > 0 && strings.HasPrefix(text, " "):
			line++
		}
	}
	// Close on scanner failure too, so Git cannot block on a full pipe.
	out.Close()
	return cmd.Wait() == nil && s.Err() == nil && len(pending) == 0
}
