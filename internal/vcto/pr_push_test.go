package vcto

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPushVerifiedFix(t *testing.T) {
	dir := t.TempDir()
	src, bare := filepath.Join(dir, "src"), filepath.Join(dir, "origin.git")
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		return run(append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
	}
	const branch = "dev/val-test-fix"
	run("init", "--bare", "-b", "main", bare)
	run("init", "-b", "main", src)
	git(src, "commit", "--allow-empty", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(src, "target.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(src, "add", "target.txt")
	git(src, "commit", "-q", "-m", "target")
	head := git(src, "rev-parse", "HEAD")
	base := git(src, "rev-parse", "HEAD^")
	git(src, "remote", "add", "origin", bare)
	// The production path commits with the checkout's own identity config;
	// the fixture must not depend on the host's global git settings.
	git(src, "config", "user.name", "Fixture")
	git(src, "config", "user.email", "fixture@example.test")
	git(src, "push", "-q", "origin", head+":refs/heads/"+branch)
	git(src, "branch", branch, head)
	remoteRefs := func() string {
		t.Helper()
		return run("ls-remote", bare)
	}

	// Build the exact patch the controller would retain alongside the record.
	wt := filepath.Join(dir, "stage")
	git(src, "worktree", "add", "--detach", wt, head)
	if err := os.WriteFile(filepath.Join(wt, "target.txt"), []byte("fixed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patchRaw, err := exec.Command("git", "-C", wt, "-c", "user.name=F", "-c", "user.email=f@t.test",
		"diff", "--no-ext-diff", "--no-textconv", "--binary", "--no-color", head, "--", "target.txt").Output()
	if err != nil {
		t.Fatal(err)
	}
	patch := patchRaw
	git(src, "worktree", "remove", "--force", wt)
	if len(patch) == 0 || !strings.Contains(string(patch), "+fixed") {
		t.Fatal("no patch built")
	}
	patchSHA := fmt.Sprintf("%x", sha256.Sum256(patch))
	checkSHA := fmt.Sprintf("%x", sha256.Sum256([]byte("grep -Fxq fixed target.txt")))
	patchPath := filepath.Join(dir, "fix.patch")
	if err := os.WriteFile(patchPath, patch, 0600); err != nil {
		t.Fatal(err)
	}

	writeEvidence := func(name, findingID, headSHA, state string, eligible bool) string {
		t.Helper()
		e := remediationEvidence{
			Job: "pr-job", ReviewRun: "review-1", FindingID: findingID, Reviewer: "independent",
			Fixer: "other", Head: headSHA, Path: "target.txt", State: state,
			CheckSHA256: checkSHA, PatchPath: patchPath, PatchSHA256: patchSHA,
			EvidencePath: filepath.Join(dir, name), Eligible: eligible,
		}
		data, err := json.Marshal(struct {
			*remediationEvidence
			Run     string   `json:"run_id"`
			Changes []string `json:"changed_files"`
			Output  string   `json:"output"`
		}{&e, "run-1", []string{"target.txt"}, "one test passed"})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	evidence := writeEvidence("verification.json", "demo/api#3:"+head, head, "passed", true)

	// Fake gh: live PR snapshot, default branch, and branch protection.
	shim := t.TempDir()
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	fixture := strings.NewReplacer(
		"acme/demo", "demo/api",
		strings.Repeat("a", 40), head,
		`"APPROVED"`, `"CHANGES_REQUESTED"`,
		`"headRefOid":"`, `"headRefName":"`+branch+`","headRefOid":"`,
	).Replace(activityFixture)
	node := strings.TrimSuffix(strings.SplitN(fixture, `"nodes":[`, 2)[1], `]}}}}`)
	live := `{"data":{"repository":{"nameWithOwner":"demo/api","pullRequest":{"author":{"login":"dev"},"baseRefOid":"` + base + `","isCrossRepository":false,` + node[1:] + `}}}`
	t.Setenv("PUSH_FIXTURE", live)
	if err := os.WriteFile(filepath.Join(shim, "gh"), []byte(`#!/bin/sh
set -eu
[ "$1" = api ] || exit 1
case "$2" in
  graphql) printf '%s\n' "$PUSH_FIXTURE" ;;
  repos/demo/api) printf '%s\n' '{"default_branch":"main"}' ;;
  repos/demo/api/branches/dev%2Fval-test-fix)
    if [ "${PUSH_PROTECTED:-}" = 1 ]; then
      printf '%s\n' '{"protected":true}'
    else
      printf '%s\n' '{"protected":false}'
    fi ;;
  repos/demo/api/branches/main) printf '%s\n' '{"protected":false}' ;;
  *) exit 1 ;;
esac
`), 0o700); err != nil {
		t.Fatal(err)
	}

	db := filepath.Join(dir, "ledger.db")
	l, err := OpenLedger(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	o := PRPushOptions{Repo: "demo/api", PR: 3, Checkout: src, DB: db, Evidence: evidence,
		Policy: PRPushPolicy{Repo: "demo/api", Authors: []string{"dev"}, Branches: []string{branch}, AllowPush: true}}

	before := remoteRefs()
	preview, err := PushVerifiedFix(t.Context(), o)
	if err != nil || preview.State != "preview" || preview.Branch != branch || preview.Head != head ||
		preview.PatchSHA256 != patchSHA || preview.Protected || preview.Remote != bare || !preview.Eligible {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	if remoteRefs() != before {
		t.Fatal("preview touched remote refs")
	}

	o.Apply, o.Branch = true, branch
	applied, err := PushVerifiedFix(t.Context(), o)
	if err != nil || applied.State != "pushed" || applied.PushedSHA == "" || applied.PushedSHA == head {
		t.Fatalf("apply: %+v %v", applied, err)
	}
	refs := remoteRefs()
	if !strings.Contains(refs, applied.PushedSHA+"\trefs/heads/"+branch) {
		t.Fatalf("remote missing pushed SHA: %s", refs)
	}
	if content := git(src, "show", applied.PushedSHA+":target.txt"); content != "fixed" {
		t.Fatalf("pushed content wrong: %q", content)
	}
	if parent := git(src, "rev-parse", applied.PushedSHA+"^"); parent != head {
		t.Fatal("push was not a fast-forward child of the verified head")
	}
	if message := git(src, "log", "-1", "--format=%B", applied.PushedSHA); !strings.Contains(message, "Patch SHA-256: "+patchSHA) {
		t.Fatalf("commit message lacks evidence: %q", message)
	}
	replay, err := PushVerifiedFix(t.Context(), o)
	if err != nil || replay.State != "already_pushed" || replay.PushedSHA != applied.PushedSHA {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	if remoteRefs() != refs {
		t.Fatal("replay changed remote refs")
	}

	refuse := func(name string, mutate func(*PRPushOptions), want string) {
		t.Helper()
		opts := o
		mutate(&opts)
		if _, err := PushVerifiedFix(t.Context(), opts); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: want %q, got %v", name, want, err)
		}
		if remoteRefs() != refs {
			t.Fatalf("%s changed remote refs", name)
		}
	}
	refuse("allow_push off", func(x *PRPushOptions) { x.Policy.AllowPush = false }, "require an enrolled repository")
	refuse("unapproved branch", func(x *PRPushOptions) { x.Policy.Branches = []string{"other/name"} }, "not an approved branch")
	refuse("wrong author", func(x *PRPushOptions) { x.Policy.Authors = []string{"stranger"} }, "author is not enrolled")
	refuse("missing branch confirm", func(x *PRPushOptions) { x.Branch = "" }, "requires --branch")
	refuse("wrong branch confirm", func(x *PRPushOptions) { x.Branch = "other/name" }, "does not match --branch")
	refuse("failed check", func(x *PRPushOptions) {
		x.Evidence = writeEvidence("failed.json", "demo/api#3:"+head, head, "failed", false)
	}, "not a passed, push-eligible")
	refuse("stale head", func(x *PRPushOptions) {
		x.Evidence = writeEvidence("stale.json", "demo/api#3:"+base, base, "passed", true)
	}, "moved past the verified fix")
	refuse("tampered patch", func(x *PRPushOptions) {
		if err := os.WriteFile(patchPath, append(patch, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
		x.Evidence = writeEvidence("tampered.json", "demo/api#3:"+head, head, "passed", true)
	}, "digest does not match")
	if err := os.WriteFile(patchPath, patch, 0600); err != nil {
		t.Fatal(err)
	}
	refuse("unsafe record", func(x *PRPushOptions) {
		if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte(`{"job":"x"}`), 0600); err != nil {
			t.Fatal(err)
		}
		x.Evidence = filepath.Join(dir, "broken.json")
	}, "verification contract")
	t.Run("fork", func(t *testing.T) {
		t.Setenv("PUSH_FIXTURE", strings.Replace(live, `"isCrossRepository":false`, `"isCrossRepository":true`, 1))
		defer t.Setenv("PUSH_FIXTURE", live)
		refuse("fork", func(x *PRPushOptions) {}, "fork")
	})
	t.Run("protected branch", func(t *testing.T) {
		t.Setenv("PUSH_PROTECTED", "1")
		defer t.Setenv("PUSH_PROTECTED", "")
		refuse("protected", func(x *PRPushOptions) {}, "protected")
	})
	t.Run("default branch", func(t *testing.T) {
		t.Setenv("PUSH_FIXTURE", strings.Replace(live, `"headRefName":"`+branch, `"headRefName":"main`, 1))
		defer t.Setenv("PUSH_FIXTURE", live)
		refuse("default", func(x *PRPushOptions) {
			x.Branch, x.Policy.Branches = "main", []string{"main"}
		}, "default branch")
	})

	reset := func() {
		t.Helper()
		git(src, "push", "-q", "--force", "origin", head+":refs/heads/"+branch)
		if remoteRefs() != before {
			t.Fatal("test reset failed")
		}
	}
	t.Run("concurrent update", func(t *testing.T) {
		reset()
		git(src, "checkout", "-q", "-b", "conc", head)
		if err := os.WriteFile(filepath.Join(src, "raced.txt"), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		git(src, "add", "raced.txt")
		git(src, "commit", "-q", "-m", "race")
		git(src, "push", "-q", "origin", "conc:refs/heads/"+branch)
		git(src, "checkout", "-q", branch)
		git(src, "branch", "-q", "-D", "conc")
		opts := o
		opts.Evidence = writeEvidence("concurrent.json", "demo/api#3:race"+head, head, "passed", true)
		if _, err := PushVerifiedFix(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "claim retained") {
			t.Fatalf("concurrent push not refused: %v", err)
		}
		if _, err := PushVerifiedFix(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "already attempted") {
			t.Fatalf("uncertain claim retried blindly: %v", err)
		}
	})
	t.Run("interrupted read-back", func(t *testing.T) {
		reset()
		gitShim := t.TempDir()
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("REAL_GIT", realGit)
		t.Setenv("PATH", gitShim+string(os.PathListSeparator)+os.Getenv("PATH"))
		if err := os.WriteFile(filepath.Join(gitShim, "git"), []byte(`#!/bin/sh
if [ "${PUSH_LSREMOTE_FAIL:-}" = 1 ] && [ "$3" = ls-remote ]; then exit 1; fi
exec "$REAL_GIT" "$@"
`), 0o700); err != nil {
			t.Fatal(err)
		}
		opts := o
		opts.Evidence = writeEvidence("readback.json", "demo/api#3:read"+head, head, "passed", true)
		t.Setenv("PUSH_LSREMOTE_FAIL", "1")
		if _, err := PushVerifiedFix(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "read-back failed") {
			t.Fatalf("interrupted read-back accepted: %v", err)
		}
		if _, err := PushVerifiedFix(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "already attempted") {
			t.Fatalf("uncertain claim retried blindly: %v", err)
		}
		if remoteRefs() == before {
			t.Fatal("expected the pushed commit to reach the remote")
		}
	})
}
