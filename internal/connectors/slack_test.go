package connectors

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// testConnector bundles a connector with its collaborators for tests.
type testConnector struct {
	*SlackConnector
	store *FakeStore

	mu     sync.Mutex
	opened []string
}

// newTestConnector wires a connector against a fake Slack API server, a
// recorded browser launch, and an in-memory store, listening on the fixed
// loopback redirect host the tests complete the callback against.
func newTestConnector(t *testing.T, slack *httptest.Server) *testConnector {
	t.Helper()
	store := &FakeStore{}
	tc := &testConnector{store: store}
	c := NewSlackConnector(SlackConfig{ClientID: "CXfixture", RedirectHost: "127.0.0.1:18765"}, store)
	if slack != nil {
		// The connector uses fixed Slack URLs; rewrite them to the fake.
		c.HTTPClient = &http.Client{Transport: rewriteTransport{to: slack.URL}}
	}
	c.OpenBrowser = func(u string) error {
		tc.mu.Lock()
		defer tc.mu.Unlock()
		tc.opened = append(tc.opened, u)
		return nil
	}
	c.Listen = func(host string) (net.Listener, error) { return net.Listen("tcp", host) }
	c.Timeout = 10 * time.Second
	tc.SlackConnector = c
	return tc
}

// openedURLs returns a snapshot of captured consent URLs.
func (tc *testConnector) openedURLs() []string {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	return append([]string(nil), tc.opened...)
}

// waitOpened blocks until the consent URL has been captured.
func (tc *testConnector) waitOpened(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(tc.openedURLs()) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("browser was never opened")
}

func (tc *testConnector) consentState(t *testing.T) string {
	t.Helper()
	tc.waitOpened(t)
	u := tc.openedURLs()[0]
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatalf("parse consent URL: %v", err)
	}
	return parsed.Query().Get("state")
}

// rewriteTransport sends every request to the fake server, preserving path.
type rewriteTransport struct{ to string }

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u, err := url.Parse(r.to + req.URL.Path)
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.URL = u
	clone.Host = u.Host
	return http.DefaultTransport.RoundTrip(clone)
}

// fakeSlack serves oauth.v2.access + auth.test with configurable bodies.
func fakeSlack(t *testing.T, accessBody, testBody map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/oauth.v2.access":
			_ = json.NewEncoder(w).Encode(accessBody)
		case "/api/auth.test":
			_ = json.NewEncoder(w).Encode(testBody)
		default:
			http.NotFound(w, r)
		}
	}))
}

func happyAccess() map[string]any {
	return map[string]any{
		"ok": true, "access_token": "xoxb-fixture-token", "token_type": "bot",
		"team":        map[string]any{"name": "Vala", "id": "T123"},
		"bot_user_id": "U123", "bot_id": "B123",
	}
}

func happyAuthTest() map[string]any {
	return map[string]any{
		"ok": true, "team": "Vala", "team_id": "T123",
		"user": "Temper VCTO", "bot_id": "B123",
	}
}

func hitCallback(t *testing.T, query string) {
	t.Helper()
	resp, err := http.Get("http://127.0.0.1:18765/callback" + query)
	if err != nil {
		t.Errorf("callback: %v", err)
		return
	}
	resp.Body.Close()
}

// TestConnectHappyPath drives the full flow: consent URL built with state,
// callback consumed, exchange called, token verified and stored, listener
// torn down afterward.
func TestConnectHappyPath(t *testing.T) {
	slack := fakeSlack(t, happyAccess(), happyAuthTest())
	defer slack.Close()
	tc := newTestConnector(t, slack)

	done := make(chan struct{})
	go func() {
		defer close(done)
		state := tc.consentState(t)
		hitCallback(t, "?code=fixture-code&state="+state)
	}()
	token, err := tc.Connect(context.Background())
	<-done
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if token.Team != "Vala" || token.BotUser != "Temper VCTO" || token.Auth != "xoxb-fixture-token" {
		t.Fatalf("unexpected token: %+v", token)
	}
	if tc.store.Saved != 1 {
		t.Fatalf("expected exactly one save, got %d", tc.store.Saved)
	}
	consent := tc.openedURLs()[0]
	if !strings.Contains(consent, "client_id=CXfixture") || !strings.Contains(consent, "state=") {
		t.Fatalf("consent URL missing params: %s", consent)
	}
	redacted := token.Redacted()
	if !strings.Contains(redacted, "xoxb-fi…") || strings.Contains(redacted, token.Auth) {
		t.Fatalf("redacted form leaks the token: %q", redacted)
	}
	// The listener must be torn down after Connect returns. Use a fresh
	// transport with keep-alives disabled so this is a NEW connection attempt
	// (the default client would reuse the pooled callback connection).
	fresh := &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
		Timeout:   2 * time.Second,
	}
	if resp, err := fresh.Get("http://127.0.0.1:18765/callback"); err == nil {
		resp.Body.Close()
		t.Fatal("callback listener should be closed after Connect")
	}
}

// TestCallbackRejectsStateMismatch proves CSRF: wrong state never reaches
// the exchange and nothing is stored.
func TestCallbackRejectsStateMismatch(t *testing.T) {
	slack := fakeSlack(t, happyAccess(), happyAuthTest())
	defer slack.Close()
	tc := newTestConnector(t, slack)

	done := make(chan struct{})
	go func() {
		defer close(done)
		tc.waitOpened(t)
		hitCallback(t, "?code=evil&state=wrong")
	}()
	_, err := tc.Connect(context.Background())
	<-done
	if err == nil || !strings.Contains(err.Error(), "state mismatch") {
		t.Fatalf("expected state mismatch, got %v", err)
	}
	if tc.store.Saved != 0 {
		t.Fatal("nothing must be stored on CSRF rejection")
	}
}

// TestConnectRejectsSlackErrorParam proves Slack's own error response
// (user clicked Deny) surfaces and stores nothing.
func TestConnectRejectsSlackErrorParam(t *testing.T) {
	tc := newTestConnector(t, nil)

	done := make(chan struct{})
	go func() {
		defer close(done)
		state := tc.consentState(t)
		hitCallback(t, "?error=access_denied&state="+state)
	}()
	_, err := tc.Connect(context.Background())
	<-done
	if err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("expected access_denied, got %v", err)
	}
	if tc.store.Saved != 0 {
		t.Fatal("nothing must be stored when consent is denied")
	}
}

// TestExchangeRejectedBySlack proves a failing token exchange stores nothing.
func TestExchangeRejectedBySlack(t *testing.T) {
	slack := fakeSlack(t, map[string]any{"ok": false, "error": "invalid_code"}, happyAuthTest())
	defer slack.Close()
	tc := newTestConnector(t, slack)
	_, err := tc.exchange(context.Background(), "bad-code")
	if err == nil || !strings.Contains(err.Error(), "invalid_code") {
		t.Fatalf("expected invalid_code, got %v", err)
	}
	if tc.store.Saved != 0 {
		t.Fatal("rejected exchange must not persist")
	}
}

// TestAuthTestFailureBlocksStorage proves an unverifiable token is never
// saved, even when the exchange itself succeeded.
func TestAuthTestFailureBlocksStorage(t *testing.T) {
	slack := fakeSlack(t, happyAccess(), map[string]any{"ok": false, "error": "invalid_auth"})
	defer slack.Close()
	tc := newTestConnector(t, slack)
	_, err := tc.exchange(context.Background(), "code")
	if err == nil || !strings.Contains(err.Error(), "invalid_auth") {
		t.Fatalf("expected invalid_auth, got %v", err)
	}
	if tc.store.Saved != 0 {
		t.Fatal("unverified token must not be stored")
	}
}

// TestConnectTimeout proves the flow gives up cleanly without storing.
func TestConnectTimeout(t *testing.T) {
	tc := newTestConnector(t, nil)
	tc.Timeout = 100 * time.Millisecond
	_, err := tc.Connect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout, got %v", err)
	}
	if tc.store.Saved != 0 {
		t.Fatal("timeout must not persist")
	}
	if len(tc.openedURLs()) != 1 {
		t.Fatalf("browser should have been opened once, got %v", tc.openedURLs())
	}
}

// TestConnectRequiresConfig proves missing client ID / redirect host fail
// fast before any listener or browser work.
func TestConnectRequiresConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  SlackConfig
		hint string
	}{
		{"no client id", SlackConfig{RedirectHost: "127.0.0.1:18765"}, "client ID"},
		{"no redirect", SlackConfig{ClientID: "CX"}, "redirect host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewSlackConnector(tc.cfg, &FakeStore{})
			_, err := c.Connect(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.hint) {
				t.Fatalf("expected %q, got %v", tc.hint, err)
			}
		})
	}
}

// TestStatusAndDisconnect prove the non-connect paths: absent credential is
// "not connected", stored credential is redacted, disconnect clears it.
func TestStatusAndDisconnect(t *testing.T) {
	store := &FakeStore{}
	c := NewSlackConnector(SlackConfig{ClientID: "CX", RedirectHost: "127.0.0.1:18765"}, store)

	connected, info, err := c.Status(context.Background())
	if err != nil || connected || info != "" {
		t.Fatalf("expected not connected: %v %v %q", connected, err, info)
	}

	if err := store.Save(SlackToken{Auth: "xoxb-supersecret-token", Team: "Vala", BotUser: "Temper"}); err != nil {
		t.Fatal(err)
	}
	connected, info, err = c.Status(context.Background())
	if err != nil || !connected {
		t.Fatalf("expected connected: %v %v", connected, err)
	}
	if strings.Contains(info, "supersecret-token") {
		t.Fatalf("status leaks the token: %q", info)
	}
	if !strings.Contains(info, "Vala") {
		t.Fatalf("status should name the team: %q", info)
	}

	if err := c.Disconnect(); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	connected, _, err = c.Status(context.Background())
	if err != nil || connected {
		t.Fatalf("expected disconnected after delete: %v %v", connected, err)
	}
	// Disconnecting twice must not error.
	if err := c.Disconnect(); err != nil {
		t.Fatalf("second disconnect: %v", err)
	}
}

// TestConsentURLShape pins the authorize URL contract the Slack app must
// match (redirect + scopes).
func TestConsentURLShape(t *testing.T) {
	c := NewSlackConnector(SlackConfig{ClientID: "CX", RedirectHost: "127.0.0.1:18765"}, &FakeStore{})
	u, err := c.consentURL("nonce")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if parsed.Scheme != "https" || parsed.Host != "slack.com" || parsed.Path != "/oauth/v2/authorize" {
		t.Fatalf("unexpected consent endpoint: %s", u)
	}
	if q.Get("client_id") != "CX" || q.Get("state") != "nonce" ||
		q.Get("redirect_uri") != "http://127.0.0.1:18765/callback" ||
		q.Get("scope") != SlackScopes {
		t.Fatalf("consent params wrong: %v", q)
	}
	if q.Get("scope") == "" {
		t.Fatal("scopes must not be empty")
	}
}

// TestKeychainStoreRoundTrip verifies the security-invocation shape with a
// recorder — no real Keychain needed.
func TestKeychainStoreRoundTrip(t *testing.T) {
	var calls [][]string
	var writeValue string
	s := &KeychainStore{Account: "slack", Command: func(name string, args ...string) ([]byte, error) {
		calls = append(calls, args)
		if len(args) > 0 && args[0] == "find-generic-password" && writeValue == "" {
			return nil, fmt.Errorf("could not be found") // absent
		}
		if len(args) > 0 && args[0] == "find-generic-password" {
			return []byte(writeValue), nil
		}
		for i, a := range args {
			if a == "-w" && i+1 < len(args) && strings.HasPrefix(args[i+1], "{") {
				writeValue = args[i+1]
			}
		}
		return nil, nil
	}}

	// Absent → ErrNotConnected.
	if _, err := s.Load(); err != ErrNotConnected {
		t.Fatalf("expected ErrNotConnected, got %v", err)
	}
	// Save → Load round trip.
	want := SlackToken{Auth: "xoxb-rt", Team: "Vala", TeamID: "T1", BotUser: "bot", BotID: "B1"}
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("round trip mismatch: %+v vs %+v", got, want)
	}
	// Save must delete-then-add on platforms where a Keychain exists
	// (keychain add refuses existing entries). Delete is a deliberate
	// no-op on non-darwin, so only the add is expected there.
	var sawDelete, sawAdd bool
	for _, args := range calls {
		if len(args) > 0 && args[0] == "delete-generic-password" {
			sawDelete = true
		}
		if len(args) > 0 && args[0] == "add-generic-password" {
			sawAdd = true
		}
	}
	if !sawAdd {
		t.Fatalf("Save must add: %v", calls)
	}
	if runtime.GOOS == "darwin" && !sawDelete {
		t.Fatalf("Save must delete before add on darwin: %v", calls)
	}
	// Delete-when-absent must be a no-op.
	s.Command = func(name string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("SecKeychainItemNotFound")
	}
	if err := s.Delete(); err != nil {
		t.Fatalf("delete-when-absent: %v", err)
	}
}
