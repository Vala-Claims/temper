package prsandbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	outputDir = ".temper-output"
	diffName  = "temper-pr.diff"
	maxReport = 2 << 20
	maxPatch  = 32 << 20
)

var unsafeFile = errors.New("unsafe PR sandbox file")

// An edit job that changed nothing did not do its work, even when the worker
// exits cleanly, as it does when it reaches its time limit.
var errNoChanges = errors.New("worker changed no files")
var reports = []string{"temper-pr-report.md", "temper-pr-report.json"}

// Job identifies the revisions and write scope fixed by the controller.
type Job struct {
	Action, Head, Base, Previous string
}

type digest [sha256.Size]byte

func excluded(name string) bool {
	return name == ".git" || name == ".temper" || name == ".omp" || name == ".env" || strings.HasPrefix(name, ".env.")
}

// Copy regular files from the fresh, dedicated worktree, never its .git pointer
// or links. Hash the source so only actual remediation edits are imported.
func stage(ctx context.Context, workspace, dst string, job Job) (map[string]digest, error) {
	before := make(map[string]digest)
	err := filepath.WalkDir(workspace, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == workspace {
			return nil
		}
		if excluded(d.Name()) || d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(workspace, path)
		if err != nil {
			return err
		}
		if job.Action == "verify" && rel == reports[0] && d.Type().IsRegular() {
			return nil
		}
		if rel == diffName || rel == outputDir || rel == reports[0] || rel == reports[1] {
			return unsafeFile
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.Mkdir(target, 0700)
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return unsafeFile
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|info.Mode()&0100)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, h), in)
		closeErr := out.Close()
		if err != nil {
			return err
		}
		before[rel] = digest(h.Sum(nil))
		return closeErr
	})
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(filepath.Join(dst, outputDir), 0700); err != nil {
		return nil, err
	}
	if job.Action == "review" || job.Action == "incremental" || job.Action == "remediate" || job.Action == "conflict" {
		cmd := job.diff(ctx, workspace)
		out, err := os.OpenFile(filepath.Join(dst, diffName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		cmd.Stdout = out
		err = cmd.Run()
		closeErr := out.Close()
		if err != nil || closeErr != nil {
			return nil, errors.New("pinned PR diff unavailable")
		}
	}
	return before, nil
}

// ErrReportRejected indicates a worker finished but supplied unsafe output.
var ErrReportRejected = errors.New("unsafe PR report")

// ReadReport reads a bounded regular report after the worker has exited.
func ReadReport(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxReport {
		return nil, ErrReportRejected
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Nlink != 1 {
		return nil, ErrReportRejected
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrReportRejected
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, ErrReportRejected
	}
	data, err := io.ReadAll(io.LimitReader(f, maxReport+1))
	if err != nil || len(data) > maxReport || int64(len(data)) != info.Size() {
		return nil, ErrReportRejected
	}
	return data, nil
}

// The namespace and its descendants must be gone before result intake.
func collect(workspace, source, output string, before map[string]digest, edit bool) error {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range reports {
		path := filepath.Join(output, name)
		data, err := ReadReport(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if !edit {
		return nil
	}
	// Validate the whole patch before touching source. No links, metadata,
	// special files or permission changes cross the boundary.
	changes := map[string][]byte{}
	remaining := int64(maxPatch)
	err = filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == source {
			return nil
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if excluded(d.Name()) || rel == reports[0] || rel == reports[1] || rel == "pr-checks.json" {
			return unsafeFile
		}
		if rel == outputDir && d.IsDir() {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return unsafeFile
		}
		if rel == diffName {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		size, err := io.Copy(h, f)
		if err != nil {
			return err
		}
		old, exists := before[rel]
		delete(before, rel)
		if exists && digest(h.Sum(nil)) == old {
			return nil
		}
		if rel == "pr-comments.json" {
			return unsafeFile
		}
		remaining -= size
		if remaining < 0 || len(changes) >= 100 {
			return unsafeFile
		}
		// Omitted symlinks in the original tree cannot become patch targets.
		for parent := filepath.Dir(rel); parent != "."; parent = filepath.Dir(parent) {
			i, e := root.Lstat(parent)
			if e == nil && !i.IsDir() || e != nil && !errors.Is(e, os.ErrNotExist) {
				return unsafeFile
			}
		}
		if !exists {
			if _, e := root.Lstat(rel); !errors.Is(e, os.ErrNotExist) {
				return unsafeFile
			}
		}
		changes[rel], err = os.ReadFile(path)
		return err
	})
	if _, removed := before["pr-comments.json"]; removed {
		return unsafeFile
	}
	if err != nil || len(before)+len(changes) > 100 {
		return unsafeFile
	}
	for rel, data := range changes {
		if err := root.MkdirAll(filepath.Dir(rel), 0700); err != nil {
			return err
		}
		if err := root.WriteFile(rel, data, 0600); err != nil {
			return err
		}
	}
	for rel := range before {
		if err := root.Remove(rel); err != nil {
			return err
		}
	}
	if len(changes) == 0 && len(before) == 0 {
		return errNoChanges
	}
	return nil
}
