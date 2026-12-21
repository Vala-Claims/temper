package cli

import (
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
)

func TestSplitAgentArgs(t *testing.T) {
	cfg := config.Defaults()
	id, goal, err := splitAgentArgs([]string{"hermes"}, cfg, "")
	if err != nil || id != "hermes" || goal != "" {
		t.Fatalf("%s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"hermes", "fix", "the", "tests"}, cfg, "")
	if err != nil || id != "hermes" || goal != "fix the tests" {
		t.Fatalf("%s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"check", "hermes", "docs"}, cfg, "")
	if err != nil || id != "" || goal != "check hermes docs" {
		t.Fatalf("%s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"opencode", "ship", "it"}, cfg, "")
	if err != nil || id != "opencode" || goal != "ship it" {
		t.Fatalf("opencode %s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"muse", "fix", "auth"}, cfg, "")
	if err != nil || id != "muse" || goal != "fix auth" {
		t.Fatalf("muse %s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"muse-code", "ship"}, cfg, "")
	if err != nil || id != "muse-code" || goal != "ship" {
		t.Fatalf("muse-code %s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"claude", "fix", "auth"}, cfg, "")
	if err != nil || id != "claude" || goal != "fix auth" {
		t.Fatalf("claude %s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"claude-code", "ship"}, cfg, "")
	if err != nil || id != "claude-code" || goal != "ship" {
		t.Fatalf("claude-code %s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"codex", "fix", "auth"}, cfg, "")
	if err != nil || id != "codex" || goal != "fix auth" {
		t.Fatalf("codex %s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"native", "do", "it"}, cfg, "")
	if err != nil || id != "native" || goal != "do it" {
		t.Fatalf("%s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"still a goal"}, cfg, "hermes")
	if err != nil || id != "hermes" || goal != "still a goal" {
		t.Fatalf("flag %s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"cursor", "watch", "this"}, cfg, "")
	if err != nil || id != "cursor" || goal != "watch this" {
		t.Fatalf("cursor %s %q %v", id, goal, err)
	}
	cfg.Agents["aider"] = config.Agent{Type: "exec", Command: "aider"}
	id, goal, err = splitAgentArgs([]string{"aider", "fix", "auth"}, cfg, "")
	if err != nil || id != "aider" || goal != "fix auth" {
		t.Fatalf("exec token %s %q %v", id, goal, err)
	}
	id, goal, err = splitAgentArgs([]string{"fix", "auth"}, cfg, "aider")
	if err != nil || id != "aider" || goal != "fix auth" {
		t.Fatalf("exec flag %s %q %v", id, goal, err)
	}
}

func TestParseCursorSession(t *testing.T) {
	_, sess, all := parseCursorSession("all")
	if sess != "" || !all {
		t.Fatalf("%q %v", sess, all)
	}
	_, sess, all = parseCursorSession("*")
	if sess != "" || !all {
		t.Fatalf("star %q %v", sess, all)
	}
	_, sess, all = parseCursorSession("abc-123")
	if sess != "abc-123" || all {
		t.Fatalf("id %q %v", sess, all)
	}
}
