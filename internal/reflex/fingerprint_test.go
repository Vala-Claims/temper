package reflex

import "testing"

func TestFingerprintErrorSameFailureVolatileDetails(t *testing.T) {
	a := FingerprintError("=== RUN   TestAdd\n    add_test.go:42: want 3 got 2\nFAIL\tgithub.com/Vala-Claims/temper/internal/run\t0.123s\nat /var/folders/xx/T/temper-run-1234/x.go:9 pid 4211")
	b := FingerprintError("=== RUN   TestAdd\n    add_test.go:87: want 3 got 2\nFAIL\tgithub.com/Vala-Claims/temper/internal/run\t1.904s\nat /tmp/temper-run-987/x.go:12 pid 8123")
	if a != b {
		t.Fatalf("same failure, volatile details: %s != %s", a, b)
	}
}

func TestFingerprintErrorDifferentTestsDiffer(t *testing.T) {
	a := FingerprintError("--- FAIL: TestAdd (0.01s)\n    add_test.go:10: want 3 got 2")
	b := FingerprintError("--- FAIL: TestSub (0.01s)\n    sub_test.go:10: want 3 got 2")
	c := FingerprintError("--- FAIL: TestAdd (0.01s)\n    add_test.go:10: want 3 got 4")
	if a == b || a == c || b == c {
		t.Fatalf("different failures collided: %s %s %s", a, b, c)
	}
}

func TestFingerprintErrorGoTestVsCompiler(t *testing.T) {
	a := FingerprintError("undefined: Foo\n\t./main.go:12:5")
	b := FingerprintError("undefined: Foo\n\t./main.go:99:5")
	if a != b {
		t.Fatalf("compiler error line changed fingerprint: %s != %s", a, b)
	}
	if a == FingerprintError("undefined: Bar") {
		t.Fatal("different symbol collided")
	}
}

func TestFingerprintRepoStateUnchanged(t *testing.T) {
	// Fingerprint stays byte-exact for repository state: any change matters.
	if Fingerprint("a:1") == Fingerprint("a:2") {
		t.Fatal("Fingerprint must stay exact")
	}
	if FingerprintError("a:1") != FingerprintError("a:2") {
		t.Fatal("FingerprintError should ignore bare :n suffixes")
	}
}

func TestFingerprintErrorDurationAndHex(t *testing.T) {
	a := FingerprintError("panic: boom at 0x1a2b3c after 42ms")
	b := FingerprintError("panic: boom at 0xdeadbeef after 3.2s")
	if a != b {
		t.Fatalf("duration/hex changed fingerprint: %s != %s", a, b)
	}
}
