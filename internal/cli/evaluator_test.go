package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEvaluatorSuggestion(t *testing.T) {
	dir := t.TempDir()
	if got := evaluatorSuggestion(dir); got != "" {
		t.Fatalf("unrecognised workspace: %q", got)
	}
	if err := writeFile(filepath.Join(dir, "go.mod"), "module x\n"); err != nil {
		t.Fatal(err)
	}
	if got := evaluatorSuggestion(dir); got != "go test ./..." {
		t.Fatalf("go workspace: %q", got)
	}
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}
