package vcto

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolicyVersionsRoundTrip(t *testing.T) {
	ctx := context.Background()
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	file := "/home/op/.config/temper/vcto/pr-review-policy.json"
	v1 := []byte(`{"repo":"demo/api","max_concurrent":2}`)
	v2 := []byte(`{"repo":"demo/api","max_concurrent":4}`)
	h1, err := ledger.RecordPolicyVersion(ctx, file, v1)
	if err != nil || h1 != PolicyVersionHash(v1) {
		t.Fatalf("record v1: %q %v", h1, err)
	}
	h2, err := ledger.RecordPolicyVersion(ctx, file, v2)
	if err != nil || h2 == h1 {
		t.Fatalf("record v2: %q %v", h2, err)
	}
	// Re-recording identical bytes is idempotent apart from last_seen.
	if again, err := ledger.RecordPolicyVersion(ctx, file, v1); err != nil || again != h1 {
		t.Fatalf("re-record v1: %q %v", again, err)
	}
	versions, err := ledger.ListPolicyVersions(ctx, file)
	if err != nil || len(versions) != 2 || versions[0].Version != h1 || versions[1].Version != h2 {
		t.Fatalf("list: %+v %v", versions, err)
	}
	if versions[0].LastSeen.Before(versions[0].FirstSeen) || versions[0].Bytes != len(v1) {
		t.Fatalf("list metadata: %+v", versions[0])
	}
	// Full hash and unique prefix both resolve to the exact bytes.
	content, resolved, err := ledger.PolicyVersionContent(ctx, file, h2)
	if err != nil || resolved != h2 || string(content) != string(v2) {
		t.Fatalf("resolve full: %q %q %v", resolved, content, err)
	}
	prefix := h1
	for len(prefix) > 8 && strings.HasPrefix(h2, prefix) {
		prefix = prefix[:len(prefix)-1]
	}
	content, resolved, err = ledger.PolicyVersionContent(ctx, file, prefix)
	if err != nil || resolved != h1 || string(content) != string(v1) {
		t.Fatalf("resolve prefix %q: %q %v", prefix, resolved, err)
	}
	if _, _, err := ledger.PolicyVersionContent(ctx, file, "zzzz"); err == nil || !strings.Contains(err.Error(), "no recorded version") {
		t.Fatalf("unknown version: %v", err)
	}
	// A colliding one-character prefix refuses to guess.
	collision := ""
	for i := 0; ; i++ {
		candidate := []byte(fmt.Sprintf(`{"repo":"demo/api","max_concurrent":%d}`, 10+i))
		h := PolicyVersionHash(candidate)
		if h[:1] == h1[:1] || h[:1] == h2[:1] {
			collision = h
			if _, err := ledger.RecordPolicyVersion(ctx, file, candidate); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if _, _, err := ledger.PolicyVersionContent(ctx, file, collision[:1]); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("ambiguous prefix: %v", err)
	}
	if _, err := ledger.RecordPolicyVersion(ctx, file, nil); err == nil {
		t.Fatal("empty content recorded")
	}
}

func TestPolicyRestoreByteIdentical(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	original := []byte(`{"repo":"demo/api","routes":["review"]}`)
	if err := os.WriteFile(path, []byte(`{"repo":"demo/api","routes":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestorePolicyFile(path, original); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(original) {
		t.Fatalf("restored bytes: %q %v", got, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode not preserved: %v %v", info, err)
	}
	// Restoring onto a missing file creates it 0644.
	missing := filepath.Join(dir, "new.json")
	if err := RestorePolicyFile(missing, original); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(missing)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("new file mode: %v %v", info, err)
	}
}

func TestMaxConcurrentByRouteValidation(t *testing.T) {
	base := func(caps map[string]int) PRDispatchOptions {
		return PRDispatchOptions{Repo: "demo/api", Policy: PRPolicy{Repo: "demo/api", MaxConcurrentByRoute: caps}}
	}
	for name, caps := range map[string]map[string]int{
		"unknown route": {"bogus": 1},
		"negative":      {"review": -1},
		"above range":   {"review": 65},
	} {
		if err := base(caps).validate(); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}
	for name, caps := range map[string]map[string]int{
		"nil":       nil,
		"zero off":  {"review": 0},
		"in range":  {"review": 1, "classify": 64},
		"reconcile": {"reconcile": 2},
	} {
		if err := base(caps).validate(); err != nil {
			t.Fatalf("%s: unexpected error: %v", name, err)
		}
	}
}
