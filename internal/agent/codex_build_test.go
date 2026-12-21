package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCodexBuildProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	const script = `#!/bin/sh
if [ "$1 $2" = "login status" ]; then
  printf '%s\n' "$LOGIN_STATUS"
  exit 0
fi
[ -z "$OPENAI_API_KEY" ] || exit 9
[ "$PWD" = "$EXPECTED_ROOT" ] || exit 8
case " $* " in *" --sandbox workspace-write "*) ;; *) exit 7 ;; esac
case " $* " in *" forced_login_method=\"chatgpt\" "*) ;; *) exit 6 ;; esac
IFS= read -r goal || [ "$goal" = "fixture task" ] || exit 5
[ "$goal" = "fixture task" ] || exit 4
printf '%s\n' '{"type":"thread.started"}' "$EVENT"
`
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OPENAI_API_KEY", "fixture-only")
	// The shim sees no injected credential or fake login status through the allowlist.
	if _, err := ResolveCodexBuild(context.Background()); err == nil {
		t.Fatal("expected unauthenticated launch to be rejected")
	}
	for _, tc := range []struct {
		name, event string
		ok          bool
	}{
		{"complete", `{"type":"turn.completed"}`, true},
		{"failed", `{"type":"turn.failed"}`, false},
		{"missing terminal", `{"type":"turn.started"}`, false},
		{"malformed", `broken`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := CodexBuild{binary: bin, env: []string{"EXPECTED_ROOT=" + dir, "EVENT=" + tc.event}}
			if err := b.Execute(context.Background(), dir, "fixture-model", "fixture task"); (err == nil) != tc.ok {
				t.Fatalf("unexpected completion: %v", err)
			}
		})
	}
}
