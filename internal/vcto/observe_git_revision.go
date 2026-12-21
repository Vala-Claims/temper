package vcto

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

// ObserverGitRevision verifies that a merged revision is present on a
// remote Git ref — "merge is deploy" for repositories released from the
// branch itself (CLIs, libraries, docs sites) rather than rolled out to a
// serving target.
const ObserverGitRevision ObserverKind = "git-revision"

// gitRevisionObserver checks a remote ref using plain, read-only git
// commands. Two modes:
//
//   - no expected revision: reports the observed ref's tip (a revision that
//     exists only on an unmerged branch is never "deployed")
//   - expected revision: attests that specific merged commit is REACHABLE
//     from the ref. On an active branch the tip moves after every merge, so
//     tip equality cannot answer "is <merge-sha> live?" once a later PR
//     merges; reachability can. This mode clones the repository into a temp
//     directory (removed afterward) and runs `git cat-file -e <sha>^{commit}`.
//
// No credentials are required for public repositories; private ones use the
// caller's normal git credential helper.
type gitRevisionObserver struct {
	cfg config.VCTODeploymentObserver
	run runner
	// expectedRevision, when non-empty, is a 40-character SHA the caller
	// attests must be reachable from the ref.
	expectedRevision string
}

func newGitRevisionObserver(cfg config.VCTODeploymentObserver, run runner, expectedRevision string) (*gitRevisionObserver, error) {
	if cfg.Repository == "" || !repoPattern.MatchString(cfg.Repository) {
		return nil, fmt.Errorf("repository must be an OWNER/REPO GitHub path")
	}
	if strings.ContainsAny(cfg.Repository, " \t\n'\";") {
		return nil, fmt.Errorf("repository must not contain shell metacharacters")
	}
	if cfg.Ref != "" && (strings.ContainsAny(cfg.Ref, " \t\n'\";~^:?*[") || strings.HasPrefix(cfg.Ref, "-")) {
		return nil, fmt.Errorf("ref must be a plain git ref name without shell metacharacters")
	}
	if expectedRevision != "" && !gitHubHead.MatchString(expectedRevision) {
		return nil, fmt.Errorf("expected revision must be a 40-character Git SHA")
	}
	return &gitRevisionObserver{cfg: cfg, run: run, expectedRevision: strings.ToLower(expectedRevision)}, nil
}

// Observe reports the deployed revision: the observed ref's tip normally,
// or — when an expected revision is given — proof that the commit is
// reachable from the ref. Every path is a read: no push, no fetch into
// caller state, and the reachability clone lives in a removed temp dir.
func (o *gitRevisionObserver) Observe(ctx context.Context, target string, clock func() time.Time) (DeploymentObservation, error) {
	ref := o.cfg.Ref
	if ref == "" {
		ref = "main"
	}
	if o.expectedRevision != "" {
		return o.observeReachable(ctx, target, ref, clock())
	}
	remote := "https://github.com/" + o.cfg.Repository
	out, err := o.run(ctx, "git", "ls-remote", remote, ref)
	if err != nil {
		return DeploymentObservation{}, fmt.Errorf("read remote ref %s@%s: %w", o.cfg.Repository, ref, err)
	}
	return parseGitRevisionTip(target, ref, string(out), clock())
}

// observeReachable clones the repository single-branch on the observed ref
// into a temp directory (deleted on return), then proves the expected
// revision resolves to a commit. Single-branch on the ref is what makes the
// proof meaningful: the commit must be reachable from that ref, not merely
// exist somewhere on the remote.
func (o *gitRevisionObserver) observeReachable(ctx context.Context, target, ref string, now time.Time) (DeploymentObservation, error) {
	dir, err := os.MkdirTemp("", "temper-observe-")
	if err != nil {
		return DeploymentObservation{}, fmt.Errorf("create temp clone dir: %w", err)
	}
	defer os.RemoveAll(dir)
	remote := "https://github.com/" + o.cfg.Repository
	if _, err := o.run(ctx, "git", "clone", "--quiet", "--single-branch", "--branch", ref, remote, dir); err != nil {
		return DeploymentObservation{}, fmt.Errorf("clone %s@%s: %w", o.cfg.Repository, ref, err)
	}
	spec := o.expectedRevision + "^{commit}"
	if _, err := o.run(ctx, "git", "-C", dir, "cat-file", "-e", spec); err != nil {
		return DeploymentObservation{}, fmt.Errorf("revision %s is not reachable from %s@%s (not deployed): %w",
			o.expectedRevision, o.cfg.Repository, ref, err)
	}
	return DeploymentObservation{Target: target, Revision: o.expectedRevision, At: now.UTC()}, nil
}

// parseGitRevisionTip turns `git ls-remote` output into an observation of
// the observed ref's tip. A revision that exists only on an unmerged ref is
// never reported as deployed.
func parseGitRevisionTip(target, ref, lsRemote string, now time.Time) (DeploymentObservation, error) {
	tip := ""
	for _, line := range strings.Split(lsRemote, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		sha, name := fields[0], fields[1]
		// Compare case-insensitively: Git SHAs are hex, and remote tooling
		// may advertise them either way.
		if strings.EqualFold(strings.TrimPrefix(name, "refs/heads/"), ref) && gitHubHead.MatchString(sha) {
			tip = sha
			break
		}
	}
	if tip == "" {
		return DeploymentObservation{}, fmt.Errorf("remote ref %q not found or not a 40-character revision", ref)
	}
	return DeploymentObservation{Target: target, Revision: strings.ToLower(tip), At: now.UTC()}, nil
}
