package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type activityValue struct {
	Name       string `json:"name,omitempty"`
	State      string `json:"state,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}
type prSnapshot struct {
	State string                   `json:"state"`
	Head  string                   `json:"head,omitempty"`
	Items map[string]activityValue `json:"items,omitempty"`
}
type prCheckpoint struct {
	Jobs       []PRJob            `json:"jobs,omitempty"`
	LastChange time.Time          `json:"last_change,omitempty"`
	Version    int                `json:"version"`
	Repo       string             `json:"repo"`
	PRs        map[int]prSnapshot `json:"prs"`
}

// PRPoll is a read-only JSON report; the baseline contains no historical events.
type PRPoll struct {
	Repo       string     `json:"repo"`
	ObservedAt time.Time  `json:"observed_at"`
	Baseline   bool       `json:"baseline"`
	Open       int        `json:"open"`
	Changes    []PRChange `json:"changes"`
}

// PRChange identifies an observed transition. ID is the GitHub node ID for
// comments, reviews, threads and CI contexts. Discussion bodies are never read.
type PRChange struct {
	Number int            `json:"number"`
	Head   string         `json:"head"`
	Type   string         `json:"type"`
	ID     string         `json:"id,omitempty"`
	Before *activityValue `json:"before,omitempty"`
	After  *activityValue `json:"after,omitempty"`
}

func (r *PRPoll) compare(n int, old, now prSnapshot) {
	emit := func(kind, id string, before, after *activityValue) {
		r.Changes = append(r.Changes, PRChange{Number: n, Head: now.Head, Type: kind, ID: id, Before: before, After: after})
	}
	if old.State != now.State {
		kind := "pr." + strings.ToLower(now.State)
		if now.State == "OPEN" {
			kind = "pr.opened"
			if old.State != "" {
				kind = "pr.reopened"
			}
		}
		emit(kind, "", nil, nil)
		if old.State != "" && now.State == "OPEN" {
			return
		} // don't replay discussions from before closure
	}
	pushed := old.Head != "" && old.Head != now.Head
	if pushed {
		emit("head.updated", "", &activityValue{State: old.Head}, &activityValue{State: now.Head})
	}
	keys := maps.Clone(now.Items)
	maps.Copy(keys, old.Items)
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		kind, id, object := strings.Cut(key, ":")
		a, was := old.Items[key]
		b, is := now.Items[key]
		switch {
		case was && is && a != b:
			emit(kind+".updated", id, &a, &b)
		case !was && is && (object || old.State != ""):
			emit(kind+".added", id, nil, &b)
		case was && !is:
			// Prior-head checks are not deleted when a new commit replaces the head.
			if pushed && (kind == "check" || kind == "status" || kind == "rollup") {
				continue
			}
			emit(kind+".removed", id, &a, nil)
		}
	}
}

// PollPRs reads one complete snapshot and outputs its changes before advancing
// the checkpoint. Callers must use one writer per path. A failed output or
// checkpoint can replay events but cannot silently acknowledge missing output.
func PollPRs(ctx context.Context, repo, path string, out io.Writer) error {
	return pollPRs(ctx, repo, path, out, func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "gh", args...).Output()
	})
}

func pollPRs(ctx context.Context, repo, path string, out io.Writer, run activityRun) error {
	var old prCheckpoint
	raw, err := os.ReadFile(path)
	baseline := errors.Is(err, os.ErrNotExist)
	if !baseline {
		if err != nil {
			return fmt.Errorf("read PR checkpoint: %w", err)
		}
		if err := json.Unmarshal(raw, &old); err != nil {
			return fmt.Errorf("decode PR checkpoint: %w", err)
		}
		if old.Version != 1 || !strings.EqualFold(old.Repo, repo) || old.PRs == nil {
			return fmt.Errorf("incompatible PR checkpoint for %s", repo)
		}
		for n, p := range old.PRs {
			if n <= 0 || !(p.State == "CLOSED" || p.State == "MERGED" || (p.State == "OPEN" && gitHubHead.MatchString(p.Head) && p.Items["title"].State != "")) {
				return fmt.Errorf("invalid PR checkpoint entry #%d", n)
			}
		}
	}
	current, err := readActivity(ctx, repo, old.PRs, run)
	if err != nil {
		return err
	}
	r := PRPoll{Repo: repo, ObservedAt: time.Now().UTC(), Baseline: baseline, Changes: []PRChange{}}
	for _, n := range slices.Sorted(maps.Keys(current)) {
		p := current[n]
		if !baseline && (p.State == "OPEN" || old.PRs[n].State == "OPEN") {
			r.compare(n, old.PRs[n], p)
		}
		if p.State == "OPEN" {
			r.Open++
		} else {
			current[n] = prSnapshot{State: p.State}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("write PR report: %w", err)
	}
	// A successful poll is recorded even when nothing changed, so a quiet
	// repository can still prove the scanner is alive.
	if err := writeHeartbeat(path, repo, r.ObservedAt); err != nil {
		return fmt.Errorf("write watcher heartbeat: %w", err)
	}
	if !baseline && len(r.Changes) == 0 {
		return nil
	}
	jobs := routePRs(r, current, old.Jobs)
	if err := savePRCheckpoint(path, prCheckpoint{Version: 1, Repo: repo, PRs: current, Jobs: jobs, LastChange: r.ObservedAt}); err != nil {
		return fmt.Errorf("save PR checkpoint: %w", err)
	}
	return nil
}

func savePRCheckpoint(path string, checkpoint prCheckpoint) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pr-watch-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(checkpoint)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
