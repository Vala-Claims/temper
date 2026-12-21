package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/connectors"
)

// TestSlackTokenEnvironmentWins proves the env var stays authoritative so
// existing automation using SLACK_BOT_TOKEN is untouched.
func TestSlackTokenEnvironmentWins(t *testing.T) {
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-from-env")
	got, err := slackToken()
	if err != nil {
		t.Fatalf("slackToken: %v", err)
	}
	if got != "xoxb-from-env" {
		t.Fatalf("env token not used: %q", got)
	}
}

// TestSlackTokenAbsent gives an actionable error naming both remedies.
// (On this darwin dev box the keychain is reachable but empty, so the
// not-connected path is exercised; on Linux the store-unsupported path is.)
func TestSlackTokenAbsent(t *testing.T) {
	t.Setenv("SLACK_BOT_TOKEN", "")
	// Inject an empty fake store — never read the real Keychain, which may
	// hold a live token on a developer machine.
	_, err := tokenFromStore(&connectors.FakeStore{})
	if err == nil {
		t.Fatal("expected an error when no stored credential exists")
	}
	if !strings.Contains(err.Error(), "connectors slack connect") && !strings.Contains(err.Error(), "SLACK_BOT_TOKEN") {
		t.Fatalf("error must name a remedy: %v", err)
	}
}

// TestSlackTokenFromStore proves the stored-credential path returns the
// auth token when one exists.
func TestSlackTokenFromStore(t *testing.T) {
	store := &connectors.FakeStore{}
	if err := store.Save(connectors.SlackToken{Auth: "xoxb-stored", Team: "Vala"}); err != nil {
		t.Fatal(err)
	}
	got, err := tokenFromStore(store)
	if err != nil || got != "xoxb-stored" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// TestConnectorsCommandShape pins the subcommand surface so a rename of
// connect/status/disconnect fails loudly here rather than in docs.
func TestConnectorsCommandShape(t *testing.T) {
	cmd := root()
	cmd.SetArgs([]string{"vcto", "connectors", "--help"})
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}
	help := out.String()
	for _, want := range []string{"slack", "list"} {
		if !strings.Contains(help, want) {
			t.Fatalf("expected %q in connectors help:\n%s", want, help)
		}
	}
	for _, sub := range []string{"connect", "status", "disconnect"} {
		out.Reset()
		cmd.SetArgs([]string{"vcto", "connectors", "slack", sub, "--help"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("execute slack %s: %v", sub, err)
		}
		if !strings.Contains(out.String(), sub) {
			t.Fatalf("expected %q in slack subcommand help", sub)
		}
	}
	out.Reset()
	cmd.SetArgs([]string{"vcto", "connectors", "list", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute connectors list --help: %v", err)
	}
	if !strings.Contains(out.String(), "list") {
		t.Fatalf("expected %q in connectors list help", "list")
	}
}

// TestConnectorEntryFromStoreConnected proves a connected credential is
// reported with a redacted summary, never the full token.
func TestConnectorEntryFromStoreConnected(t *testing.T) {
	store := &connectors.FakeStore{}
	full := "xoxb-super-secret-full-token-value"
	if err := store.Save(connectors.SlackToken{Auth: full, Team: "Vala", BotUser: "temper-bot"}); err != nil {
		t.Fatal(err)
	}
	entry := connectorEntryFromStore(context.Background(), "slack", store)
	if !entry.Connected {
		t.Fatalf("expected connected entry: %+v", entry)
	}
	if entry.Name != "slack" {
		t.Fatalf("expected name slack, got %q", entry.Name)
	}
	if entry.Reason != "" {
		t.Fatalf("connected entry should carry no reason: %+v", entry)
	}
	if entry.Credential == "" {
		t.Fatalf("expected a redacted credential summary: %+v", entry)
	}
	if strings.Contains(entry.Credential, full) {
		t.Fatalf("credential summary leaked the full token: %q", entry.Credential)
	}

	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), full) {
		t.Fatalf("encoded entry leaked the full token: %s", encoded)
	}
}

// TestConnectorEntryFromStoreNotConnected proves an empty store reports
// connected: false with no credential and no spurious reason (store errors
// are the only case that gets a reason).
func TestConnectorEntryFromStoreNotConnected(t *testing.T) {
	entry := connectorEntryFromStore(context.Background(), "slack", &connectors.FakeStore{})
	if entry.Connected {
		t.Fatalf("expected not connected: %+v", entry)
	}
	if entry.Credential != "" {
		t.Fatalf("not-connected entry must carry no credential: %+v", entry)
	}
	if entry.Reason != "" {
		t.Fatalf("a merely-absent credential is not an error: %+v", entry)
	}
}
