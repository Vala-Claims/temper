package tui

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// gitStatus is the footer rollup of `git status --porcelain=v1 -b` for the
// run's workspace, refreshed on a time gate from the tick loop (never per
// render). Fail-open: a workspace that is not a git checkout simply renders
// nothing.
type gitStatus struct {
	Branch string
	Dirty  int // changed + untracked paths
	Staged int // subset of Dirty with a staged change
	Ahead  int
	Behind int
}

type gitStatusMsg struct{ st gitStatus }

func loadGitStatus(ws string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// core.fsmonitor=false: a wedged fsmonitor daemon would otherwise
		// stall every refresh into the 2s timeout and blank the line.
		out, err := exec.CommandContext(ctx, "git", "-C", ws, "-c", "core.fsmonitor=false", "status", "--porcelain=v1", "-b").Output()
		if err != nil {
			return gitStatusMsg{}
		}
		return gitStatusMsg{st: parseGitPorcelain(string(out))}
	}
}

// parseGitPorcelain parses `git status --porcelain=v1 -b` output.
func parseGitPorcelain(out string) gitStatus {
	var st gitStatus
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			if st.Branch == "" {
				st.Branch, st.Ahead, st.Behind = parseGitBranchLine(line)
			}
			continue
		}
		st.Dirty++
		if len(line) >= 2 && line[0] != ' ' && line[0] != '?' {
			st.Staged++
		}
	}
	return st
}

func parseGitBranchLine(line string) (branch string, ahead, behind int) {
	rest := strings.TrimPrefix(line, "## ")
	if strings.HasPrefix(rest, "No commits yet on ") {
		return strings.TrimPrefix(rest, "No commits yet on "), 0, 0
	}
	if rest == "HEAD (no branch)" {
		return "(detached)", 0, 0
	}
	branch = rest
	if i := strings.Index(rest, "..."); i >= 0 {
		branch = rest[:i]
	}
	if i := strings.Index(rest, "["); i >= 0 {
		seg := rest[i:]
		ahead = gitCountAfter(seg, "ahead ")
		behind = gitCountAfter(seg, "behind ")
	}
	return branch, ahead, behind
}

func gitCountAfter(seg, key string) int {
	i := strings.Index(seg, key)
	if i < 0 {
		return 0
	}
	num := ""
	for _, r := range seg[i+len(key):] {
		if r < '0' || r > '9' {
			break
		}
		num += string(r)
	}
	n, _ := strconv.Atoi(num)
	return n
}

// gitLine renders the footer segment; "" when there is nothing to show.
func (st gitStatus) gitLine() string {
	if st.Branch == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("git " + st.Branch)
	if st.Dirty > 0 {
		b.WriteString(" · ")
		b.WriteString(strconv.Itoa(st.Dirty))
		b.WriteString(" dirty")
		if st.Staged > 0 {
			b.WriteString(" (")
			b.WriteString(strconv.Itoa(st.Staged))
			b.WriteString(" staged)")
		}
	}
	if st.Ahead > 0 {
		b.WriteString(" ↑")
		b.WriteString(strconv.Itoa(st.Ahead))
	}
	if st.Behind > 0 {
		b.WriteString(" ↓")
		b.WriteString(strconv.Itoa(st.Behind))
	}
	return b.String()
}
