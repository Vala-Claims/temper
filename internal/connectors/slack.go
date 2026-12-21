// Package connectors implements third-party credential onboarding for the
// Temper dashboard and CLI: an OAuth authorization-code flow against a
// localhost callback, verified before anything is persisted, plus a
// platform credential store (macOS Keychain) shared by every surface.
//
// Every external dependency — HTTP transport, browser launch, listener
// factory, credential store — is injectable so the flow is fully testable
// without a network or a real Keychain.
package connectors

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SlackScopes are the bot scopes Temper's review notifications require.
// Kept here (not config) because they define the connector's contract with
// the bundled manifest in docs/slack-app-manifest.json.
const SlackScopes = "chat:write,chat:write.public,channels:read,groups:read,users:read"

// SlackConfig identifies the Slack app the flow installs.
type SlackConfig struct {
	ClientID string
	// ClientSecret is optional: only Slack apps configured with a secret
	// require it in the token exchange; when empty none is sent.
	ClientSecret string
	Scopes       string // comma-separated; defaults to SlackScopes when empty
	// RedirectHost is the callback authority, e.g. "127.0.0.1:18765". It must
	// match a redirect URL registered on the Slack app.
	RedirectHost string
}

// SlackToken is the credential persisted after a verified exchange.
type SlackToken struct {
	Auth    string `json:"auth"` // xoxb-… bot token; never logged
	Team    string `json:"team"`
	TeamID  string `json:"team_id"`
	BotUser string `json:"bot_user"`
	BotID   string `json:"bot_id"`
}

// Redacted returns a display-safe rendering for status output.
func (t SlackToken) Redacted() string {
	masked := "unknown"
	if len(t.Auth) > 8 {
		masked = t.Auth[:7] + "…"
	}
	return fmt.Sprintf("team=%s bot=%s token=%s", t.Team, t.BotUser, masked)
}

// SlackConnector runs one authorization flow. The zero value is not usable;
// construct with NewSlackConnector.
type SlackConnector struct {
	Cfg SlackConfig

	// HTTPClient talks to Slack's token endpoint and APIs.
	HTTPClient *http.Client
	// OpenBrowser launches the consent URL in the user's browser.
	OpenBrowser func(url string) error
	// Listen creates the localhost callback listener. Defaults to a fixed
	// loopback listener on the configured redirect host.
	Listen func(host string) (net.Listener, error)
	// Store persists and reads the credential.
	Store CredentialStore
	// Now is the clock; defaults to time.Now.
	Now func() time.Time
	// Timeout bounds the whole flow (waiting for the callback).
	Timeout time.Duration
}

// NewSlackConnector constructs a connector with real defaults; clientID is
// the Slack app's OAuth client ID (from the app's Basic Information page).
func NewSlackConnector(cfg SlackConfig, store CredentialStore) *SlackConnector {
	if cfg.Scopes == "" {
		cfg.Scopes = SlackScopes
	}
	return &SlackConnector{
		Cfg:         cfg,
		HTTPClient:  &http.Client{Timeout: 15 * time.Second},
		OpenBrowser: openBrowser,
		Listen:      func(host string) (net.Listener, error) { return net.Listen("tcp", host) },
		Store:       store,
		Now:         time.Now,
		Timeout:     2 * time.Minute,
	}
}

// Connect runs the full authorization-code flow and persists the verified
// credential. It returns the token only after Slack's auth.test confirms
// the token works and names the team — an unverified token is never stored.
func (c *SlackConnector) Connect(ctx context.Context) (SlackToken, error) {
	if c.Cfg.ClientID == "" {
		return SlackToken{}, fmt.Errorf("Slack client ID is required; set it in connectors config")
	}
	if c.Cfg.RedirectHost == "" {
		return SlackToken{}, fmt.Errorf("Slack redirect host is required (e.g. 127.0.0.1:18765)")
	}
	if c.Store == nil {
		return SlackToken{}, fmt.Errorf("credential store is required")
	}
	if c.Timeout <= 0 {
		c.Timeout = 2 * time.Minute
	}
	state, err := randomState()
	if err != nil {
		return SlackToken{}, err
	}
	listen := c.Listen
	if listen == nil {
		listen = func(host string) (net.Listener, error) { return net.Listen("tcp", host) }
	}
	ln, err := listen(c.Cfg.RedirectHost)
	if err != nil {
		return SlackToken{}, fmt.Errorf("start localhost callback on %s (already running another connect?): %w", c.Cfg.RedirectHost, err)
	}
	defer ln.Close()

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)
	srv := &http.Server{Handler: c.callbackHandler(state, codeCh, errCh)}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(ln)
	}()
	defer func() {
		// Close the listener first so no new callback can arrive, then drain
		// in-flight requests. (srv.Shutdown closes its listeners only
		// asynchronously, which would leave a brief accept window.)
		_ = ln.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		// Wait for Serve to observe the closed listener so Connect returns
		// only after the port is fully released.
		<-serveDone
	}()

	consent, err := c.consentURL(state)
	if err != nil {
		return SlackToken{}, err
	}
	open := c.OpenBrowser
	if open == nil {
		open = openBrowser
	}
	if err := open(consent); err != nil {
		return SlackToken{}, fmt.Errorf("open the Slack consent page (open it manually: %s): %w", consent, err)
	}

	var code string
	select {
	case code = <-codeCh:
	case err := <-errCh:
		return SlackToken{}, err
	case <-time.After(c.Timeout):
		return SlackToken{}, fmt.Errorf("timed out after %s waiting for the Slack consent callback", c.Timeout)
	case <-ctx.Done():
		return SlackToken{}, ctx.Err()
	}

	token, err := c.exchange(ctx, code)
	if err != nil {
		return SlackToken{}, err
	}
	if err := c.Store.Save(token); err != nil {
		return SlackToken{}, fmt.Errorf("persist credential: %w", err)
	}
	return token, nil
}

// consentURL builds Slack's authorize URL with a CSRF state nonce.
func (c *SlackConnector) consentURL(state string) (string, error) {
	u, err := url.Parse("https://slack.com/oauth/v2/authorize")
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("client_id", c.Cfg.ClientID)
	q.Set("scope", c.Cfg.Scopes)
	q.Set("redirect_uri", c.redirectURI())
	q.Set("state", state)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c *SlackConnector) redirectURI() string {
	return "http://" + c.Cfg.RedirectHost + "/callback"
}

// callbackHandler validates the inbound callback: state must match exactly
// (CSRF), Slack must not have returned an error, and code is required.
func (c *SlackConnector) callbackHandler(state string, codeCh chan<- string, errCh chan<- error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		fail := func(msg string) {
			http.Error(w, msg, http.StatusBadRequest)
			select {
			case errCh <- fmt.Errorf("Slack consent failed: %s", msg):
			default:
			}
		}
		if q.Get("state") != state {
			fail("state mismatch (possible CSRF; close this window and retry)")
			return
		}
		if e := q.Get("error"); e != "" {
			fail(e)
			return
		}
		code := q.Get("code")
		if code == "" {
			fail("missing authorization code")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<html><body style=\"font-family:sans-serif\"><h2>Connected to Slack</h2><p>You can close this window and return to Temper.</p></body></html>")
		select {
		case codeCh <- code:
		default:
		}
	})
}

// exchange trades the authorization code for a bot token and verifies it
// against auth.test before returning. Any error means nothing is stored.
func (c *SlackConnector) exchange(ctx context.Context, code string) (SlackToken, error) {
	form := url.Values{
		"client_id":    {c.Cfg.ClientID},
		"code":         {code},
		"redirect_uri": {c.redirectURI()},
	}
	// Apps configured with a client secret must present it here; Slack
	// rejects the exchange with `bad_client_secret` otherwise.
	if c.Cfg.ClientSecret != "" {
		form.Set("client_secret", c.Cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://slack.com/api/oauth.v2.access", strings.NewReader(form.Encode()))
	if err != nil {
		return SlackToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return SlackToken{}, fmt.Errorf("token exchange: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return SlackToken{}, fmt.Errorf("token exchange read: %w", err)
	}
	var access struct {
		OK          bool   `json:"ok"`
		Error       string `json:"error"`
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		Team        struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"team"`
		BotUserID string `json:"bot_user_id"`
		BotID     string `json:"bot_id"`
	}
	if err := json.Unmarshal(body, &access); err != nil {
		return SlackToken{}, fmt.Errorf("decode token exchange: %w", err)
	}
	if !access.OK {
		return SlackToken{}, fmt.Errorf("Slack token exchange rejected: %s", access.Error)
	}
	if access.AccessToken == "" || access.TokenType != "bot" {
		return SlackToken{}, fmt.Errorf("Slack returned no bot token (got type %q)", access.TokenType)
	}
	token := SlackToken{Auth: access.AccessToken, Team: access.Team.Name, TeamID: access.Team.ID, BotUser: access.BotUserID, BotID: access.BotID}
	verified, err := c.verify(ctx, token)
	if err != nil {
		return SlackToken{}, err
	}
	return verified, nil
}

// verify calls auth.test so a token that cannot actually talk to Slack is
// rejected before storage. Slack's response is the source of truth for the
// team and bot identity — not the values from the exchange response.
func (c *SlackConnector) verify(ctx context.Context, token SlackToken) (SlackToken, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://slack.com/api/auth.test", nil)
	if err != nil {
		return SlackToken{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token.Auth)
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return SlackToken{}, fmt.Errorf("verify token: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return SlackToken{}, fmt.Errorf("verify token read: %w", err)
	}
	var check struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Team   string `json:"team"`
		TeamID string `json:"team_id"`
		User   string `json:"user"`
		BotID  string `json:"bot_id"`
	}
	if err := json.Unmarshal(body, &check); err != nil {
		return SlackToken{}, fmt.Errorf("decode auth.test: %w", err)
	}
	if !check.OK {
		return SlackToken{}, fmt.Errorf("Slack auth.test rejected the token: %s", check.Error)
	}
	return SlackToken{
		Auth:    token.Auth,
		Team:    check.Team,
		TeamID:  check.TeamID,
		BotUser: check.User,
		BotID:   check.BotID,
	}, nil
}

// Status reports the stored credential without exposing it. A missing
// credential is (false, "", nil) — not an error.
func (c *SlackConnector) Status(ctx context.Context) (bool, string, error) {
	if c.Store == nil {
		return false, "", fmt.Errorf("credential store is required")
	}
	token, err := c.Store.Load()
	if errors.Is(err, ErrNotConnected) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, token.Redacted(), nil
}

// Disconnect removes the stored credential. Disconnecting when not
// connected is a no-op, not an error.
func (c *SlackConnector) Disconnect() error {
	if c.Store == nil {
		return fmt.Errorf("credential store is required")
	}
	return c.Store.Delete()
}

// randomState returns a URL-safe CSRF nonce.
func randomState() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate state nonce: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
