package vcto

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func gitRevisionEntry() config.VCTODeploymentObserver {
	return config.VCTODeploymentObserver{
		Kind:       string(ObserverGitRevision),
		Repository: "Vala-Claims/temper",
		Ref:        "main",
	}
}

// TestGitRevisionObserverObservesLiveRevision proves the happy path: the
// remote ref tip equals the deployed revision, observation is produced with
// the clock's time, and the invoked command is a plain read-only
// `git ls-remote <url> <ref>`.
func TestGitRevisionObserverObservesLiveRevision(t *testing.T) {
	sha := strings.Repeat("a", 40)
	var called [][]string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		called = append(called, append([]string{name}, args...))
		return []byte(sha + "\trefs/heads/main\n"), nil
	}
	clock := func() time.Time { return time.Date(2026, 11, 21, 7, 0, 0, 0, time.UTC) }
	obs, err := newGitRevisionObserver(gitRevisionEntry(), run, "")
	if err != nil {
		t.Fatalf("newGitRevisionObserver: %v", err)
	}
	got, err := obs.Observe(context.Background(), "cli", clock)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if got.Target != "cli" || got.Revision != sha || !got.At.Equal(clock()) {
		t.Fatalf("unexpected observation: %+v", got)
	}
	if len(called) != 1 {
		t.Fatalf("expected exactly one command, got %v", called)
	}
	joined := strings.Join(called[0], " ")
	for _, want := range []string{"git ls-remote", "https://github.com/Vala-Claims/temper", "main"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %q", want, joined)
		}
	}
	// Pure read: no fetch/push/checkout verbs may appear.
	for _, forbidden := range []string{" fetch", " push", " checkout", " reset"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("observer must be read-only, found %q in %q", forbidden, joined)
		}
	}
}

// TestGitRevisionObserverRejectsUnmergedRevision proves a revision that is
// not the observed ref's tip (e.g. merged nowhere, or only on another ref)
// is NOT reported as deployed.
func TestGitRevisionObserverRejectsUnmergedRevision(t *testing.T) {
	sha := strings.Repeat("b", 40)
	// The remote advertises main at a DIFFERENT revision; the expected
	// revision is not the tip.
	run := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte(strings.Repeat("c", 40) + "\trefs/heads/main\n" + sha + "\trefs/heads/feature\n"), nil
	}
	obs, err := newGitRevisionObserver(gitRevisionEntry(), run, "")
	if err != nil {
		t.Fatal(err)
	}
	// parseGitRevisionObservation only ever reports the REF TIP; there is no
	// "expected revision" input — the caller compares. Assert the tip parse.
	got, err := obs.Observe(context.Background(), "cli", time.Now)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if got.Revision != strings.Repeat("c", 40) {
		t.Fatalf("must report the ref tip, got %q", got.Revision)
	}
	if got.Revision == sha {
		t.Fatal("a non-tip ref must never be reported as the deployed revision")
	}
}

// TestGitRevisionObserverRejectsMissingRef proves an empty or garbage
// ls-remote response fails loudly rather than emitting a fabricated revision.
func TestGitRevisionObserverRejectsMissingRef(t *testing.T) {
	for name, out := range map[string]string{
		"empty":       "",
		"ref missing": strings.Repeat("a", 40) + "\trefs/heads/develop\n",
		"short sha":   "abc123\trefs/heads/main\n",
		"garbage":     "not-a-git-output\n",
	} {
		t.Run(name, func(t *testing.T) {
			run := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
				return []byte(out), nil
			}
			obs, err := newGitRevisionObserver(gitRevisionEntry(), run, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := obs.Observe(context.Background(), "cli", time.Now); err == nil {
				t.Fatalf("expected an error for %q", out)
			}
		})
	}
}

// TestGitRevisionObserverCommandFailure proves transport failures surface
// with context instead of an empty observation.
func TestGitRevisionObserverCommandFailure(t *testing.T) {
	run := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, fmt.Errorf("repository not found")
	}
	obs, err := newGitRevisionObserver(gitRevisionEntry(), run, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = obs.Observe(context.Background(), "cli", time.Now)
	if err == nil || !strings.Contains(err.Error(), "repository not found") {
		t.Fatalf("expected wrapped transport error, got %v", err)
	}
}

// TestGitRevisionObserverValidatesConfig proves malformed config entries
// (bad repository, shell metacharacters in ref) are rejected at resolve
// time — never passed to a shell.
func TestGitRevisionObserverValidatesConfig(t *testing.T) {
	run := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, fmt.Errorf("must not be invoked")
	}
	for name, entry := range map[string]config.VCTODeploymentObserver{
		"missing repository": {Kind: string(ObserverGitRevision)},
		"bad repository":     {Kind: string(ObserverGitRevision), Repository: "no-slash"},
		"metachar repository": {Kind: string(ObserverGitRevision),
			Repository: "demo/api; rm -rf /"},
		"metachar ref": {Kind: string(ObserverGitRevision),
			Repository: "demo/api", Ref: "main; curl evil"},
		"option-like ref": {Kind: string(ObserverGitRevision),
			Repository: "demo/api", Ref: "--upload-pack=evil"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := newGitRevisionObserver(entry, run, ""); err == nil {
				t.Fatal("expected config validation error")
			}
		})
	}
}

// TestResolveObserverGitRevision proves the new kind dispatches through
// the registry (the whole point of kind-discriminated config).
func TestResolveObserverGitRevision(t *testing.T) {
	run := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte(strings.Repeat("d", 40) + "\trefs/heads/main\n"), nil
	}
	obs, err := resolveObserver(ObserverGitRevision, gitRevisionEntry(), run, "")
	if err != nil {
		t.Fatalf("resolveObserver: %v", err)
	}
	if obs == nil {
		t.Fatal("expected an observer")
	}
	got, err := obs.Observe(context.Background(), "cli", time.Now)
	if err != nil || got.Revision != strings.Repeat("d", 40) {
		t.Fatalf("unexpected: %+v %v", got, err)
	}
}

// TestGitRevisionObserverReachableRevision proves the expected-revision
// mode: it clones single-branch on the ref and proves the commit resolves,
// reporting THAT revision (not the tip). This is the mode that answers
// "is merge fd71520 live?" after a later PR moved the tip.
func TestGitRevisionObserverReachableRevision(t *testing.T) {
	sha := strings.Repeat("e", 40)
	var calls [][]string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		// cat-file -e succeeds (commit exists)
		return nil, nil
	}
	obs, err := newGitRevisionObserver(gitRevisionEntry(), run, sha)
	if err != nil {
		t.Fatalf("constructor: %v", err)
	}
	got, err := obs.Observe(context.Background(), "cli", time.Now)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	// Reports the EXPECTED revision, not any tip.
	if got.Revision != sha {
		t.Fatalf("expected revision %q, got %q", sha, got.Revision)
	}
	// Exactly two commands: clone single-branch on ref, then cat-file.
	if len(calls) != 2 {
		t.Fatalf("expected clone + cat-file, got %v", calls)
	}
	clone := strings.Join(calls[0], " ")
	for _, want := range []string{"git clone", "--single-branch", "--branch main", "https://github.com/Vala-Claims/temper"} {
		if !strings.Contains(clone, want) {
			t.Fatalf("clone missing %q: %s", want, clone)
		}
	}
	cat := strings.Join(calls[1], " ")
	if !strings.Contains(cat, "cat-file -e") || !strings.Contains(cat, sha+"^{commit}") {
		t.Fatalf("cat-file missing expected spec: %s", cat)
	}
	// The temp clone directory must be gone (cleanup is deferred in Observe).
	for _, c := range calls[1:] {
		for _, a := range c {
			if strings.Contains(a, "temper-observe-") {
				dir := a
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatalf("temp clone dir not cleaned up: %s", dir)
				}
			}
		}
	}
}

// TestGitRevisionObserverUnreachableRevision proves a merged-nowhere
// revision fails loudly with "not reachable ... (not deployed)".
func TestGitRevisionObserverUnreachableRevision(t *testing.T) {
	sha := strings.Repeat("f", 40)
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[len(args)-2] == "cat-file" || strings.Contains(strings.Join(args, " "), "cat-file") {
			return nil, fmt.Errorf("exit status 128")
		}
		return nil, nil
	}
	obs, err := newGitRevisionObserver(gitRevisionEntry(), run, sha)
	if err != nil {
		t.Fatal(err)
	}
	_, err = obs.Observe(context.Background(), "cli", time.Now)
	if err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("expected reachability failure, got %v", err)
	}
}

// TestGitRevisionObserverRejectsMalformedExpectedRevision proves a
// non-SHA --revision never reaches a command line.
func TestGitRevisionObserverRejectsMalformedExpectedRevision(t *testing.T) {
	run := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, fmt.Errorf("must not be invoked")
	}
	for _, bad := range []string{"main", "abc123", "zzzz" + strings.Repeat("0", 36)} {
		if _, err := newGitRevisionObserver(gitRevisionEntry(), run, bad); err == nil {
			t.Fatalf("expected rejection of %q", bad)
		}
	}
}
