package vcto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Vala-Claims/temper/internal/prsandbox"
)

const reviewReportStoreDir = "reports"

// reviewReportStorePath keeps a custom ledger's reports beside that ledger.
// The historical relative default instead uses the standard user-state dir so
// running from a checkout never places admitted evidence in that checkout.
func reviewReportStorePath(ledgerPath string) (string, error) {
	if filepath.Clean(ledgerPath) == DefaultLedgerPath {
		state := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
		if state != "" {
			if !filepath.IsAbs(state) {
				return "", fmt.Errorf("XDG_STATE_HOME must be absolute for the VCTO review report store")
			}
			return filepath.Join(state, "temper", "vcto", reviewReportStoreDir), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("locate user state directory for VCTO review reports: %w", err)
		}
		if home == "" {
			return "", fmt.Errorf("locate user state directory for VCTO review reports: home is empty")
		}
		return filepath.Join(home, ".local", "state", "temper", "vcto", reviewReportStoreDir), nil
	}
	abs, err := filepath.Abs(ledgerPath)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(abs), reviewReportStoreDir), nil
}

// admittedReviewReportError marks evidence that can be replaced by a fresh
// review. Configuration and database errors remain ordinary hard failures.
type admittedReviewReportError struct {
	admission reviewAdmission
	reason    string
	err       error
}

func (e *admittedReviewReportError) Error() string {
	return "admitted review report " + e.reason
}

func (e *admittedReviewReportError) Unwrap() error { return e.err }

func reportError(a reviewAdmission, reason string, err error) error {
	return &admittedReviewReportError{admission: a, reason: reason, err: err}
}

// assertOutsideGit rejects both ordinary repositories (.git directory) and
// linked worktrees (.git file), including when the report root does not exist
// yet but one of its existing ancestors is inside a worktree.
func assertOutsideGit(path string) error {
	probe := path
	for {
		_, err := os.Lstat(probe)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return fmt.Errorf("report store has no existing ancestor")
		}
		probe = parent
	}
	resolved, err := filepath.EvalSymlinks(probe)
	if err != nil {
		return err
	}
	for current := resolved; ; current = filepath.Dir(current) {
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			return fmt.Errorf("VCTO review report store must be outside every Git repository and worktree; configure --db outside the checkout")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
	}
}

func (l *Ledger) reviewReportRoot(create bool) (string, error) {
	if l.reportStore == "" {
		return "", fmt.Errorf("VCTO review report store is not configured")
	}
	root := l.reportStore
	if err := assertOutsideGit(root); err != nil {
		return "", err
	}
	if create {
		if err := os.MkdirAll(root, 0700); err != nil {
			return "", err
		}
	}
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) && !create {
		return root, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("VCTO review report store must be a private non-symlink directory (0700)")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if err := assertOutsideGit(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

func validContentDigest(digest string) bool {
	decoded, err := hex.DecodeString(digest)
	return err == nil && len(decoded) == sha256.Size && strings.ToLower(digest) == digest
}

func readDurableReportBytes(path, digest string) ([]byte, error) {
	if !validContentDigest(digest) {
		return nil, fmt.Errorf("invalid report content digest")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0600 {
		return nil, fmt.Errorf("durable report must be a private regular file (0600)")
	}
	data, err := prsandbox.ReadReport(path)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return nil, fmt.Errorf("durable report content digest mismatch")
	}
	return data, nil
}

// persistReviewReport copies worker output before admission. The ledger row is
// written only after the durable file is complete, synced and read back.
func (l *Ledger) persistReviewReport(source, extension string) (string, string, error) {
	data, err := prsandbox.ReadReport(source)
	if err != nil {
		return "", "", err
	}
	root, err := l.reviewReportRoot(true)
	if err != nil {
		return "", "", err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	path := filepath.Join(root, digest+extension)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		stored, readErr := readDurableReportBytes(path, digest)
		if readErr != nil || !bytes.Equal(stored, data) {
			return "", "", fmt.Errorf("existing durable review report is unsafe or does not match its content digest")
		}
		return path, digest, nil
	}
	if err != nil {
		return "", "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(path)
		}
	}()
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(0600)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return "", "", err
	}
	stored, err := readDurableReportBytes(path, digest)
	if err != nil || !bytes.Equal(stored, data) {
		return "", "", fmt.Errorf("could not verify durable review report after writing")
	}
	complete = true
	return path, digest, nil
}

func (l *Ledger) readDurableReviewReport(a reviewAdmission) ([]byte, error) {
	root, err := l.reviewReportRoot(false)
	if err != nil {
		return nil, err
	}
	if a.ContentDigest == "" {
		return nil, reportError(a, "from a legacy admission has no durable copy; fresh review required", nil)
	}
	if !validContentDigest(a.ContentDigest) || a.Path != filepath.Join(root, a.ContentDigest+".json") {
		return nil, reportError(a, "has an unsafe durable-store path; fresh review required", nil)
	}
	data, err := readDurableReportBytes(a.Path, a.ContentDigest)
	if errors.Is(err, os.ErrNotExist) {
		return nil, reportError(a, "is missing from the durable store; fresh review required", err)
	}
	if err != nil {
		return nil, reportError(a, "is unsafe, unreadable or changed in the durable store; fresh review required", err)
	}
	return data, nil
}
