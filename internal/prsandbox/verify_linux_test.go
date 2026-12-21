package prsandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsolatedVerification(t *testing.T) {
	if os.Getenv("TEMPER_TEST_BWRAP") != "1" {
		t.Skip("requires non-root Linux with Bubblewrap")
	}
	root := t.TempDir()
	for _, name := range []string{"target.txt", ".env", ".git", "temper-pr-report.md"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("fixed\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TEMPER_VERIFY_SENTINEL", "hidden")
	log, err := Verify(t.Context(), root, `
[[ ! -e .git && ! -e .env && ! -e temper-pr-report.md && ! -e /bin/omp && ! -e /spark.sock ]]
[[ -z ${TEMPER_VERIFY_SENTINEL:-} && ! -w target.txt ]]
grep -Fxq fixed target.txt
printf 'ok'`)
	if err != nil || log != "ok" {
		t.Fatalf("isolated check: %q %v", log, err)
	}
	if _, err := Verify(t.Context(), root, "grep -Fxq broken target.txt"); err == nil {
		t.Fatal("failed check passed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := Verify(ctx, root, "sleep 20"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("verification survived cancellation", err)
	}
}
