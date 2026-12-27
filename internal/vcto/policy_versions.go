package vcto

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Policy versions snapshot operator policy files into the ledger on load
// (routing experiments slice 1): every distinct content is stored once,
// first-seen wins, so `temper vcto policy rollback` can restore the exact
// bytes an earlier pass ran with. Rollback is a file restore plus an
// operator service restart — never a live mutation of a running pass.

// PolicyVersionHash names a policy content snapshot: the sha256 of the
// exact file bytes.
func PolicyVersionHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// PolicyVersion is one recorded snapshot of a policy file.
type PolicyVersion struct {
	File      string    `json:"file"`
	Version   string    `json:"version"`
	Bytes     int       `json:"bytes"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// RecordPolicyVersion stores content under its hash for file (an absolute,
// cleaned path). Re-recording identical bytes only advances last_seen.
// Returns the version hash.
func (l *Ledger) RecordPolicyVersion(ctx context.Context, file string, content []byte) (string, error) {
	if strings.TrimSpace(file) == "" || len(content) == 0 {
		return "", fmt.Errorf("policy snapshot requires a file and non-empty content")
	}
	version := PolicyVersionHash(content)
	now := time.Now().UnixNano()
	if _, err := l.db.ExecContext(ctx, `INSERT INTO policy_versions(file,version,content,first_seen_ns,last_seen_ns) VALUES (?,?,?,?,?) ON CONFLICT(file,version) DO NOTHING`,
		file, version, content, now, now); err != nil {
		return "", err
	}
	if _, err := l.db.ExecContext(ctx, `UPDATE policy_versions SET last_seen_ns=? WHERE file=? AND version=?`, now, file, version); err != nil {
		return "", err
	}
	return version, nil
}

// ListPolicyVersions returns recorded snapshots for file (all files when
// file is empty), oldest first within each file.
func (l *Ledger) ListPolicyVersions(ctx context.Context, file string) ([]PolicyVersion, error) {
	query := `SELECT file, version, length(content), first_seen_ns, last_seen_ns FROM policy_versions`
	args := []any{}
	if file != "" {
		query += ` WHERE file=?`
		args = append(args, file)
	}
	query += ` ORDER BY file ASC, first_seen_ns ASC, version ASC`
	rows, err := l.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PolicyVersion{}
	for rows.Next() {
		var v PolicyVersion
		var firstNS, lastNS int64
		if err := rows.Scan(&v.File, &v.Version, &v.Bytes, &firstNS, &lastNS); err != nil {
			return nil, err
		}
		v.FirstSeen = time.Unix(0, firstNS).UTC()
		v.LastSeen = time.Unix(0, lastNS).UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

// PolicyVersionContent resolves a version (full hash or unique prefix) for
// file to its stored bytes and full version.
func (l *Ledger) PolicyVersionContent(ctx context.Context, file, version string) ([]byte, string, error) {
	if strings.TrimSpace(file) == "" || strings.TrimSpace(version) == "" {
		return nil, "", fmt.Errorf("policy rollback requires a file and a version")
	}
	prefix := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(version)
	rows, err := l.db.QueryContext(ctx, `SELECT version, content FROM policy_versions WHERE file=? AND version LIKE ? ESCAPE '\' ORDER BY version ASC`, file, prefix+"%")
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var contents [][]byte
	var versions []string
	for rows.Next() {
		var v string
		var c []byte
		if err := rows.Scan(&v, &c); err != nil {
			return nil, "", err
		}
		versions = append(versions, v)
		contents = append(contents, c)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	switch len(versions) {
	case 0:
		return nil, "", fmt.Errorf("no recorded version %q for %s", version, file)
	case 1:
		return contents[0], versions[0], nil
	default:
		return nil, "", fmt.Errorf("version %q is ambiguous for %s; use a longer prefix", version, file)
	}
}

// RestorePolicyFile atomically replaces path with content, preserving the
// existing file's mode when present (0644 for a new file).
func RestorePolicyFile(path string, content []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".policy-rollback-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
