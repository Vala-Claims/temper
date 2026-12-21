package arbiter

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectLanguages(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":       "module demo\n",
		"package.json": "{\"dependencies\":{\"react\":\"^19\",\"next\":\"^15\"}}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := DetectLanguages(root)
	want := []string{"go", "node", "next", "react"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	if empty := DetectLanguages(t.TempDir()); len(empty) != 0 {
		t.Fatalf("empty dir should classify as nothing, got %v", empty)
	}
}
