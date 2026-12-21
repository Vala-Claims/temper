package vcto_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func tempLedgerPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "vcto.db")
}

func seedLedger(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	ledger, err := vcto.OpenLedger(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenLedger: %v", err)
	}
	defer ledger.Close()
	scope, _ := vcto.Enroll([]string{"acme/app"}, []string{"team1"})
	now := time.Now().UTC()
	_, err = vcto.Reconcile(ctx, ledger, scope, now, func(_ context.Context, _ string) ([]vcto.ObservedPR, error) {
		return []vcto.ObservedPR{}, nil
	}, func(_ context.Context, _ string) ([]vcto.ObservedIssue, error) {
		return []vcto.ObservedIssue{
			{ID: "id1", Identifier: "ENG-1", Team: "team1", Title: "t", State: "in_review", UpdatedAt: now.Add(-time.Hour)},
		}, nil
	})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
}

func TestServeCORSDeny(t *testing.T) {
	dbPath := tempLedgerPath(t)
	seedLedger(t, dbPath)
	cfg := vcto.ServeConfig{DBPath: dbPath, Addr: "127.0.0.1:8089", CORSAllowlist: []string{"https://allowed.example"}}
	h := vcto.NewServeMux(cfg)
	req := httptest.NewRequest(http.MethodGet, "/v1/snapshot", nil)
	req.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403 for denied CORS, got %d", w.Code)
	}
}

func TestServeCORSAllow(t *testing.T) {
	dbPath := tempLedgerPath(t)
	seedLedger(t, dbPath)
	cfg := vcto.ServeConfig{DBPath: dbPath, CORSAllowlist: []string{"https://allowed.example"}}
	h := vcto.NewServeMux(cfg)
	req := httptest.NewRequest(http.MethodGet, "/v1/snapshot", nil)
	req.Header.Set("Origin", "https://allowed.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200 for allowed CORS, got %d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://allowed.example" {
		t.Fatalf("want CORS header, got %q", got)
	}
}

func TestServeSnapshot304(t *testing.T) {
	dbPath := tempLedgerPath(t)
	seedLedger(t, dbPath)
	cfg := vcto.ServeConfig{DBPath: dbPath}
	h := vcto.NewServeMux(cfg)
	req1 := httptest.NewRequest(http.MethodGet, "/v1/snapshot", nil)
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("first snapshot want 200 got %d %s", w1.Code, w1.Body.String())
	}
	etag := w1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("want ETag")
	}
	req2 := httptest.NewRequest(http.MethodGet, "/v1/snapshot", nil)
	req2.Header.Set("If-None-Match", etag)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotModified {
		t.Fatalf("want 304 got %d", w2.Code)
	}
}

func TestServeUnknownWindow(t *testing.T) {
	dbPath := tempLedgerPath(t)
	seedLedger(t, dbPath)
	cfg := vcto.ServeConfig{DBPath: dbPath}
	h := vcto.NewServeMux(cfg)
	req := httptest.NewRequest(http.MethodGet, "/v1/history?window=nope", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for unknown window got %d", w.Code)
	}
}

func TestServeHealthz(t *testing.T) {
	dbPath := tempLedgerPath(t)
	seedLedger(t, dbPath)
	cfg := vcto.ServeConfig{DBPath: dbPath}
	h := vcto.NewServeMux(cfg)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("healthz want 200 got %d", w.Code)
	}
}

func TestServeNoPOST(t *testing.T) {
	cfg := vcto.ServeConfig{DBPath: tempLedgerPath(t)}
	h := vcto.NewServeMux(cfg)
	for _, path := range []string{"/healthz", "/v1/snapshot", "/v1/history", "/v1/conductor"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s want 405 got %d", path, w.Code)
		}
	}
}
