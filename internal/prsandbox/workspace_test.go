package prsandbox

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPinnedSnapshot(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	var revisions []string
	for _, v := range []string{"base", "previous", "head"} {
		if err := os.WriteFile(filepath.Join(dir, "source"), []byte(v+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "source")
		git("-c", "user.name=Fixture", "-c", "user.email=test@example.test", "commit", "-qm", v)
		revisions = append(revisions, git("rev-parse", "HEAD"))
	}
	for _, tc := range []struct{ action, minus string }{{"review", "-base"}, {"incremental", "-previous"}, {"remediate", "-base"}} {
		dst := t.TempDir()
		_, err := stage(t.Context(), dir, dst, Job{tc.action, revisions[2], revisions[0], revisions[1]})
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dst, diffName))
		if err != nil || !strings.Contains(string(b), tc.minus+"\n+head") {
			t.Fatalf("wrong diff: %s %v", b, err)
		}
		if _, err := os.Stat(filepath.Join(dst, ".git")); !os.IsNotExist(err) {
			t.Fatal("git data exposed")
		}
	}
	if _, err := stage(t.Context(), dir, t.TempDir(), Job{"incremental", revisions[2], revisions[0], strings.Repeat("a", 40)}); err == nil {
		t.Fatal("missing previous head fell back")
	}
}

func TestResultBoundary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink fixture")
	}
	for _, tc := range []string{"report link", "oversized report", "metadata", "source link", "omitted parent", "valid"} {
		t.Run(tc, func(t *testing.T) {
			host, src, out, other := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
			write := func(name, s string) {
				t.Helper()
				if err := os.WriteFile(name, []byte(s), 0600); err != nil {
					t.Fatal(err)
				}
			}
			link := func(name string) {
				t.Helper()
				if err := os.Symlink(other, name); err != nil {
					t.Fatal(err)
				}
			}
			write(host+"/file", "old")
			write(host+"/obsolete", "old")
			link(host + "/alias")
			before, err := stage(t.Context(), host, src, Job{Action: "classify"})
			if err != nil {
				t.Fatal(err)
			}
			write(src+"/file", "new")
			write(src+"/added", "new")
			if err := os.Remove(src + "/obsolete"); err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "report link":
				link(out + "/" + reports[0])
			case "oversized report":
				write(out+"/"+reports[0], strings.Repeat("x", maxReport+1))
			case "metadata":
				write(src+"/.git", "new")
			case "source link":
				link(src + "/bad")
			case "omitted parent":
				if err := os.Mkdir(src+"/alias", 0700); err != nil {
					t.Fatal(err)
				}
				write(src+"/alias/outside", "new")
			case "valid":
				write(out+"/"+reports[0], "report")
			}
			err = collect(host, src, out, before, true)
			if (err == nil) != (tc == "valid") {
				t.Fatalf("collect: %v", err)
			}
			b, err := os.ReadFile(host + "/file")
			if err != nil {
				t.Fatal(err)
			}
			if tc == "valid" {
				if string(b) != "new" {
					t.Fatal("edit lost")
				}
				if _, err := os.Stat(host + "/obsolete"); !os.IsNotExist(err) {
					t.Fatal("delete lost")
				}
				if _, err := os.Stat(host + "/added"); err != nil {
					t.Fatal(err)
				}
			} else if string(b) != "old" {
				t.Fatal("partially imported invalid edits")
			}
			if _, err := os.Stat(other + "/outside"); !os.IsNotExist(err) {
				t.Fatal("escaped")
			}
		})
	}
}

func TestEditWithoutChangesFails(t *testing.T) {
	host, src, out := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(host+"/file", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := stage(t.Context(), host, src, Job{Action: "classify"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out+"/"+reports[0], []byte("could not fix"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := collect(host, src, out, before, true); !errors.Is(err, errNoChanges) {
		t.Fatal("an unchanged edit job must fail", err)
	}
	// The explanation survives even though the job failed.
	if b, err := os.ReadFile(host + "/" + reports[0]); err != nil || string(b) != "could not fix" {
		t.Fatal("report lost", err)
	}
}

func TestProbeRejectsUnsafePolicy(t *testing.T) {
	for _, origin := range []string{"", "https://host/path", "https://user@host", "https://host?x", "http://host"} {
		if _, err := Probe(t.Context(), origin, "spark/fixture"); err == nil || !strings.Contains(err.Error(), "spark_origin") {
			t.Fatal(origin, err)
		}
	}
	for _, model := range []string{"spark/", "other/id", "spark/a,b", "spark/../model"} {
		if _, err := Probe(t.Context(), "https://example.invalid", model); err == nil || !strings.Contains(err.Error(), "spark_origin") {
			t.Fatal(model, err)
		}
	}
}
