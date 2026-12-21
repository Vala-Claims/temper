package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/connectors"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// defaultSlackRedirectHost is the loopback authority the connector listens
// on. It must match a redirect URL registered on the Slack app
// (docs/slack-app-manifest.json). Port 18765, never 8765 — 8765 is
// commonly occupied (the Hermes gateway binds it on this fleet).
const defaultSlackRedirectHost = "127.0.0.1:18765"

func vctoConnectorsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "connectors",
		Short: "Install and manage third-party connectors (OAuth)",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(vctoConnectorsSlackCmd(), vctoConnectorsListCmd())
	return cmd
}

// connectorStatusEntry is one row of `connectors list`'s JSON array.
type connectorStatusEntry struct {
	Name       string `json:"name"`
	Connected  bool   `json:"connected"`
	Credential string `json:"credential,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

func vctoConnectorsListCmd() *cobra.Command {
	var linearProfile string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Report every known connector and its status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			entries := []connectorStatusEntry{
				slackConnectorEntry(cmd.Context()),
				linearConnectorEntry(cmd.Context(), linearProfile, cmd.ErrOrStderr()),
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(entries)
		},
	}
	cmd.Flags().StringVar(&linearProfile, "linear-profile", "work", "Linear MCP OAuth profile for status (vcto sync --profile)")
	return cmd
}

func linearConnectorEntry(ctx context.Context, profile string, stderr io.Writer) connectorStatusEntry {
	if strings.TrimSpace(profile) == "" {
		profile = "work"
	}
	result, err := vcto.ConnectLinearMCP(ctx, profile, stderr)
	if err != nil {
		return connectorStatusEntry{Name: "linear", Connected: false, Reason: err.Error()}
	}
	return connectorStatusEntry{
		Name:       "linear",
		Connected:  true,
		Credential: fmt.Sprintf("profile=%s endpoint=%s tools=%d", profile, result.Endpoint, len(result.Tools)),
	}
}

// slackConnectorEntry reports the Slack connector's status for `connectors
// list`. A platform without a credential store reports connected: false
// with a reason, never a crash.
func slackConnectorEntry(ctx context.Context) connectorStatusEntry {
	store, err := slackStore()
	if err != nil {
		return connectorStatusEntry{Name: "slack", Connected: false, Reason: err.Error()}
	}
	return connectorEntryFromStore(ctx, "slack", store)
}

// connectorEntryFromStore reads one connector's status from its store. Split
// out from slackConnectorEntry so tests inject a fake store instead of
// reading the real Keychain.
func connectorEntryFromStore(ctx context.Context, name string, store connectors.CredentialStore) connectorStatusEntry {
	c := connectors.NewSlackConnector(connectors.SlackConfig{}, store)
	connected, info, err := c.Status(ctx)
	if err != nil {
		return connectorStatusEntry{Name: name, Connected: false, Reason: err.Error()}
	}
	if !connected {
		return connectorStatusEntry{Name: name, Connected: false}
	}
	return connectorStatusEntry{Name: name, Connected: true, Credential: info}
}

// slackStore returns the platform credential store, or a clear error on
// platforms with no credential store (never a file fallback for a token).
func slackStore() (connectors.CredentialStore, error) {
	if runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("Slack connector credential storage requires macOS (got %s); set SLACK_BOT_TOKEN instead", runtime.GOOS)
	}
	return connectors.NewKeychainStore("slack")
}

// newSlackConnector builds a connector from config + flags.
func newSlackConnector(cmd *cobra.Command, clientID, redirectHost string) (*connectors.SlackConnector, error) {
	cfgPath, err := cmd.Flags().GetString("config")
	if err != nil {
		return nil, err
	}
	loaded, err := config.Load(config.Flags{Config: cfgPath})
	if err != nil {
		return nil, err
	}
	if clientID == "" {
		clientID = loaded.Config.VCTO.Connectors.Slack.ClientID
	}
	if redirectHost == "" {
		redirectHost = loaded.Config.VCTO.Connectors.Slack.RedirectHost
	}
	if redirectHost == "" {
		redirectHost = defaultSlackRedirectHost
	}
	if clientID == "" {
		return nil, fmt.Errorf("Slack client ID is required: set vcto.connectors.slack.client_id in your Temper config or pass --client-id (from the Slack app's Basic Information page)")
	}
	store, err := slackStore()
	if err != nil {
		return nil, err
	}
	return connectors.NewSlackConnector(connectors.SlackConfig{
		ClientID:     clientID,
		ClientSecret: loaded.Config.VCTO.Connectors.Slack.ClientSecret,
		RedirectHost: redirectHost,
	}, store), nil
}

func vctoConnectorsSlackCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "slack",
		Short: "Connect Temper to Slack via OAuth",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(vctoSlackConnectCmd(), vctoSlackStatusCmd(), vctoSlackDisconnectCmd())
	return cmd
}

func vctoSlackConnectCmd() *cobra.Command {
	var clientID, redirectHost string
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Open the Slack consent screen and store the verified credential",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			c, err := newSlackConnector(cmd, clientID, redirectHost)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.ErrOrStderr(), "Opening your browser to Slack's consent screen; approve the Temper VCTO app. Waiting for the callback on "+defaultSlackRedirectHost+" …")
			token, err := c.Connect(ctx)
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(map[string]string{
				"state":   "connected",
				"team":    token.Team,
				"team_id": token.TeamID,
				"bot":     token.BotUser,
				"bot_id":  token.BotID,
			})
		},
	}
	cmd.Flags().StringVar(&clientID, "client-id", "", "Slack app client ID (default: vcto.connectors.slack.client_id)")
	cmd.Flags().StringVar(&redirectHost, "redirect-host", "", "callback authority (default: "+defaultSlackRedirectHost+")")
	return cmd
}

func vctoSlackStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Report the stored Slack credential without exposing it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := slackStore()
			if err != nil {
				// Platforms without a credential store report honestly.
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(map[string]any{"connected": false, "reason": err.Error()})
			}
			c := connectors.NewSlackConnector(connectors.SlackConfig{}, store)
			connected, info, err := c.Status(cmd.Context())
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(map[string]any{"connected": connected, "credential": info})
		},
	}
}

func vctoSlackDisconnectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "disconnect",
		Short: "Remove the stored Slack credential",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := slackStore()
			if err != nil {
				return err
			}
			c := connectors.NewSlackConnector(connectors.SlackConfig{}, store)
			if err := c.Disconnect(); err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(map[string]string{"state": "disconnected"})
		},
	}
}

// slackToken resolves the Slack token for a command: SLACK_BOT_TOKEN in
// the environment wins (backwards compatible for existing automation),
// otherwise the stored connector credential is used. A missing credential
// surfaces with a hint to run `temper connectors slack connect`.
func slackToken() (string, error) {
	if tok := os.Getenv("SLACK_BOT_TOKEN"); tok != "" {
		return tok, nil
	}
	store, err := slackStore()
	if err != nil {
		return "", fmt.Errorf("no Slack credential: %w (or set SLACK_BOT_TOKEN)", err)
	}
	return tokenFromStore(store)
}

// tokenFromStore reads the stored credential. Split out so tests inject a
// fake store instead of reading the real Keychain (which may hold a live
// token on a developer machine).
func tokenFromStore(store connectors.CredentialStore) (string, error) {
	token, err := store.Load()
	if errors.Is(err, connectors.ErrNotConnected) {
		return "", fmt.Errorf("Slack is not connected: run `temper connectors slack connect` (or set SLACK_BOT_TOKEN)")
	}
	if err != nil {
		return "", err
	}
	if token.Auth == "" {
		return "", fmt.Errorf("stored Slack credential is empty; reconnect with `temper connectors slack connect`")
	}
	return token.Auth, nil
}
