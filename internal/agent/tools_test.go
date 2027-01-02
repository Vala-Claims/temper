package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadWriteConfined(t *testing.T) {
	root := t.TempDir()
	tools := NativeTools(root, time.Second, ShellPolicy{})
	w, ok := Lookup(tools, "write")
	if !ok {
		t.Fatal("write")
	}
	_, files, err := w.Run(context.Background(), json.RawMessage(`{"path":"a.txt","content":"hi"}`))
	if err != nil || len(files) != 1 {
		t.Fatalf("%v %v", files, err)
	}
	r, _ := Lookup(tools, "read")
	out, _, err := r.Run(context.Background(), json.RawMessage(`{"path":"a.txt"}`))
	if err != nil || out != "hi" {
		t.Fatalf("%q %v", out, err)
	}
	_, _, err = r.Run(context.Background(), json.RawMessage(`{"path":"../secret"}`))
	if err == nil {
		t.Fatal("expected escape deny")
	}
}

func TestShellDeny(t *testing.T) {
	root := t.TempDir()
	tools := NativeTools(root, time.Second, ShellPolicy{Deny: []string{"rm -rf"}})
	sh, _ := Lookup(tools, "shell")
	_, _, err := sh.Run(context.Background(), json.RawMessage(`{"command":"rm -rf /"}`))
	if err == nil {
		t.Fatal("expected deny")
	}
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := sh.Run(context.Background(), json.RawMessage(`{"command":"echo ok"}`))
	if err != nil || out == "" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestConfinedRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	tools := NativeTools(root, time.Second, ShellPolicy{})
	r, _ := Lookup(tools, "read")
	if _, _, err := r.Run(context.Background(), json.RawMessage(`{"path":"link/secret.txt"}`)); err == nil {
		t.Fatal("read through escaping symlink")
	}
	w, _ := Lookup(tools, "write")
	if _, _, err := w.Run(context.Background(), json.RawMessage(`{"path":"link/new.txt","content":"x"}`)); err == nil {
		t.Fatal("write through escaping symlink")
	}
	// An in-root symlink still works.
	if err := os.Symlink(filepath.Join(root, "a.txt"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.Run(context.Background(), json.RawMessage(`{"path":"a.txt","content":"hi"}`)); err != nil {
		t.Fatal(err)
	}
	out, _, err := r.Run(context.Background(), json.RawMessage(`{"path":"alias"}`))
	if err != nil || out != "hi" {
		t.Fatalf("in-root alias: %q %v", out, err)
	}
}

func TestShellPolicyDenyAskAllowEnv(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TEMPER_SECRET", "ghp_abcdefghijklmnopqrstuvwx")
	t.Setenv("TEMPER_KEEP", "yes")
	pol := ShellPolicy{Policy: "deny", Allow: []string{"echo"}, Secrets: []string{"ghp_abcdefghijklmnopqrstuvwx"}}
	tools := NativeTools(root, time.Second, pol)
	sh, _ := Lookup(tools, "shell")
	if _, _, err := sh.Run(context.Background(), json.RawMessage(`{"command":"rm -rf /"}`)); err == nil {
		t.Fatal("deny policy should block rm")
	}
	out, _, err := sh.Run(context.Background(), json.RawMessage(`{"command":"echo $TEMPER_SECRET $TEMPER_KEEP"}`))
	if err != nil || out != "\n" {
		t.Fatalf("env allowlist: %q %v", out, err)
	}
	pol2 := ShellPolicy{Policy: "ask", EnvAllow: []string{"TEMPER_KEEP", "TEMPER_SECRET"}, Secrets: []string{"ghp_abcdefghijklmnopqrstuvwx"}}
	tools2 := NativeTools(root, time.Second, pol2)
	sh2, _ := Lookup(tools2, "shell")
	out, _, err = sh2.Run(context.Background(), json.RawMessage(`{"command":"printf '%s %s' ghp_abcdefghijklmnopqrstuvwx $TEMPER_KEEP"}`))
	if err != nil || out != "••• yes" {
		t.Fatalf("ask+redact: %q %v", out, err)
	}
}

func TestPatchConfined(t *testing.T) {
	root := t.TempDir()
	tools := NativeTools(root, time.Second, ShellPolicy{})
	p, _ := Lookup(tools, "patch")
	diff := "--- a/../evil\n+++ b/../evil\n@@ -0,0 +1 @@\n+x\n"
	if _, _, err := p.Run(context.Background(), json.RawMessage(`{"diff":"`+diff+`"}`)); err == nil {
		t.Fatal("patch outside root accepted")
	}
}

func TestShellAskGate(t *testing.T) {
	root := t.TempDir()
	tools := NativeTools(root, time.Second, ShellPolicy{Policy: "ask", OnAsk: func(context.Context, string) bool { return false }})
	sh, _ := Lookup(tools, "shell")
	if _, _, err := sh.Run(context.Background(), json.RawMessage(`{"command":"touch x"}`)); err == nil {
		t.Fatal("ask gate rejected, command still ran")
	}
	if _, err := os.Stat(filepath.Join(root, "x")); !os.IsNotExist(err) {
		t.Fatal("rejected command created x")
	}
	tools = NativeTools(root, time.Second, ShellPolicy{Policy: "ask", OnAsk: func(context.Context, string) bool { return true }})
	sh, _ = Lookup(tools, "shell")
	if _, _, err := sh.Run(context.Background(), json.RawMessage(`{"command":"touch y"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "y")); err != nil {
		t.Fatal("approved command did not run")
	}
}

func TestPatchConfinesNonBPaths(t *testing.T) {
	root := t.TempDir()
	tools := NativeTools(root, time.Second, ShellPolicy{})
	p, _ := Lookup(tools, "patch")
	for _, diff := range []string{
		"diff --git a/x b/../evil\n--- a/x\n+++ b/../evil\n@@ -0,0 +1 @@\n+x\n",
		"--- a/x\n+++ /etc/evil\n@@ -0,0 +1 @@\n+x\n",
		"diff --git a/x b/x\nrename to ../evil\n",
	} {
		if _, _, err := p.Run(context.Background(), json.RawMessage(`{"diff":"`+diff+`"}`)); err == nil {
			t.Fatalf("patch accepted %q", diff)
		}
	}
}

func TestRedactSecretsFormats(t *testing.T) {
	in := "token=sk-abcdefghijklmnopqrstuvwxyz AKIA1234567890ABCDEF ghp_abcdefghijklmnopqrstuvwx"
	if got := RedactSecrets(in, nil); strings.Contains(got, "sk-") || strings.Contains(got, "AKIA") {
		t.Fatalf("formats not redacted: %q", got)
	}
}
