package arbiter

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

// DetectLanguages classifies a repository root from its manifest files.
// It is marker-based and deterministic: no parsing beyond the few keys that
// disambiguate frameworks, so it stays cheap enough for every run start.
// The first entry is the primary language; frameworks follow their language.
func DetectLanguages(root string) []string {
	var out []string
	add := func(s string) {
		if s != "" && !contains(out, s) {
			out = append(out, s)
		}
	}
	if exists(filepath.Join(root, "go.mod")) {
		add("go")
	}
	if exists(filepath.Join(root, "Cargo.toml")) {
		add("rust")
	}
	if exists(filepath.Join(root, "pyproject.toml")) || exists(filepath.Join(root, "requirements.txt")) {
		add("python")
	}
	if exists(filepath.Join(root, "pom.xml")) || exists(filepath.Join(root, "build.gradle")) || exists(filepath.Join(root, "build.gradle.kts")) {
		add("java")
	}
	if pj, ok := readFile(filepath.Join(root, "package.json")); ok {
		add("node")
		for _, fw := range nodeFrameworks(pj) {
			add(fw)
		}
	}
	return out
}

// nodeFrameworks pulls framework names out of a package.json body without a
// full JSON decode: dependency values are matched on their exact keys.
func nodeFrameworks(body []byte) []string {
	var out []string
	for _, fw := range []string{"next", "nuxt", "svelte", "astro", "react", "vue"} {
		if bytes.Contains(body, []byte(`"`+fw+`"`)) {
			out = append(out, fw)
		}
	}
	return out
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readFile(path string) ([]byte, bool) {
	b, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		return nil, false
	}
	return b, true
}

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}
