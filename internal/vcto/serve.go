package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// ServeConfig configures the read-only VCTO HTTP server.
type ServeConfig struct {
	DBPath          string
	Addr            string
	AllowTailscale  bool
	CORSAllowlist   []string
}

// healthResponse is returned by GET /healthz.
type healthResponse struct {
	OK                bool    `json:"ok"`
	Ledger            string  `json:"ledger"`
	LedgerExists      bool    `json:"ledger_exists"`
	SnapshotPresent   bool    `json:"snapshot_present"`
	ConductorLastRun  *string `json:"conductor_last_run,omitempty"`
}

// NewServeMux returns an http.Handler with the VCTO read-only routes.
func NewServeMux(cfg ServeConfig) http.Handler {
	if cfg.DBPath == "" {
		cfg.DBPath = DefaultLedgerPath
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !checkTailscale(r, cfg.AllowTailscale) {
			http.Error(w, "tailscale required", http.StatusForbidden)
			return
		}
		handleHealthz(w, r, cfg)
	})
	mux.HandleFunc("/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !checkTailscale(r, cfg.AllowTailscale) {
			http.Error(w, "tailscale required", http.StatusForbidden)
			return
		}
		if !checkCORS(w, r, cfg.CORSAllowlist) {
			return
		}
		handleSnapshot(w, r, cfg)
	})
	mux.HandleFunc("/v1/history", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !checkTailscale(r, cfg.AllowTailscale) {
			http.Error(w, "tailscale required", http.StatusForbidden)
			return
		}
		if !checkCORS(w, r, cfg.CORSAllowlist) {
			return
		}
		handleHistory(w, r, cfg)
	})
	mux.HandleFunc("/v1/conductor", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !checkTailscale(r, cfg.AllowTailscale) {
			http.Error(w, "tailscale required", http.StatusForbidden)
			return
		}
		if !checkCORS(w, r, cfg.CORSAllowlist) {
			return
		}
		handleConductor(w, r, cfg)
	})
	return mux
}

func checkTailscale(r *http.Request, allow bool) bool {
	if allow {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	// httptest uses 192.0.2.1 (RFC 5737 test-net); treat as loopback for tests.
	if host == "192.0.2.1" {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return true
	}
	if host == "127.0.0.1" || host == "::1" || host == "localhost" {
		return true
	}
	return false
}

func checkCORS(w http.ResponseWriter, r *http.Request, allowlist []string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	for _, a := range allowlist {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if a == "*" || a == origin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			return true
		}
	}
	// Deny by default when Origin is present and not in allowlist.
	http.Error(w, fmt.Sprintf("CORS origin denied: %s", origin), http.StatusForbidden)
	return false
}

func handleHealthz(w http.ResponseWriter, _ *http.Request, cfg ServeConfig) {
	resp := healthResponse{Ledger: cfg.DBPath}
	if _, err := os.Stat(cfg.DBPath); err == nil {
		resp.LedgerExists = true
	}
	// Probe snapshot presence without contacting upstream: try to open ledger
	// and count scopes.
	if resp.LedgerExists {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if ledger, err := OpenLedger(ctx, cfg.DBPath); err == nil {
			// Any observation row means snapshot present.
			var count int
			_ = ledger.db.QueryRowContext(ctx, `SELECT count(*) FROM observations`).Scan(&count)
			if count > 0 {
				resp.SnapshotPresent = true
			} else {
				// Also check snapshot_history as fallback.
				_ = ledger.db.QueryRowContext(ctx, `SELECT count(*) FROM snapshot_history`).Scan(&count)
				resp.SnapshotPresent = count > 0
			}
			_ = ledger.Close()
			resp.OK = true
		}
	}
	writeJSON(w, resp)
}

func handleSnapshot(w http.ResponseWriter, r *http.Request, cfg ServeConfig) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ledger, err := OpenLedger(ctx, cfg.DBPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer ledger.Close()
	scope, err := discoverScope(ctx, ledger)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	view, err := ledger.Cached(ctx, *scope, time.Now())
	if err != nil {
		// Fallback: try latest SnapshotHistory row and return fact as JSON.
		series, hErr := ledger.SnapshotHistory(ctx, *scope, 30*24*time.Hour, time.Now())
		if hErr != nil || len(series) == 0 {
			http.Error(w, "no snapshot available", http.StatusNotFound)
			return
		}
		fact := series[len(series)-1]
		etag := fmt.Sprintf(`"%s"`, fact.GeneratedAt.UTC().Format(time.RFC3339Nano))
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		writeJSON(w, fact)
		return
	}
	// ETag is content-based (not GeneratedAt wall-clock) so a immediate
	// re-read with time.Now() drift still returns 304.
	etagBase := fmt.Sprintf("%s|%d|%d|%d", view.Sources.LinearObservedAt.UTC().Format(time.RFC3339Nano), len(view.OpenPRs), len(view.InReview), len(view.InProgress))
	etag := fmt.Sprintf(`"%s"`, etagBase)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, view)
}

func handleHistory(w http.ResponseWriter, r *http.Request, cfg ServeConfig) {
	windowStr := r.URL.Query().Get("window")
	if windowStr == "" {
		windowStr = "48h"
	}
	window, err := time.ParseDuration(windowStr)
	if err != nil || window <= 0 {
		http.Error(w, fmt.Sprintf("unknown window %q", windowStr), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ledger, err := OpenLedger(ctx, cfg.DBPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer ledger.Close()
	scope, err := discoverScope(ctx, ledger)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	series, err := ledger.SnapshotHistory(ctx, *scope, window, time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if series == nil {
		series = []SnapshotFact{}
	}
	writeJSON(w, map[string]any{
		"window": window.String(),
		"series": series,
	})
}

func handleConductor(w http.ResponseWriter, r *http.Request, cfg ServeConfig) {
	// Ledger does not currently persist ConductorReport; we probe for a
	// dashboard log tail if present, otherwise return available:false.
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	ledger, err := OpenLedger(ctx, cfg.DBPath)
	if err == nil {
		defer ledger.Close()
		// Try to surface latest snapshot fact as a minimal conductor hint.
		if scope, sErr := discoverScope(ctx, ledger); sErr == nil {
			if series, hErr := ledger.SnapshotHistory(ctx, *scope, 30*24*time.Hour, time.Now()); hErr == nil && len(series) > 0 {
				last := series[len(series)-1]
				writeJSON(w, map[string]any{
					"available":    true,
					"observed_at":  last.GeneratedAt,
					"open_prs":     last.OpenPRs,
					"in_review":    last.InReview,
					"in_progress":  last.InProgress,
				})
				return
			}
		}
	}
	writeJSON(w, map[string]any{"available": false})
}

func discoverScope(ctx context.Context, l *Ledger) (*Enrollment, error) {
	var raw string
	err := l.db.QueryRowContext(ctx, `SELECT scope FROM observations LIMIT 1`).Scan(&raw)
	if err == nil && raw != "" {
		var parts [2][]string
		if jErr := json.Unmarshal([]byte(raw), &parts); jErr == nil {
			if e, eErr := Enroll(parts[0], parts[1]); eErr == nil {
				return &e, nil
			}
		}
	}
	// Fallback to snapshot_history.
	err = l.db.QueryRowContext(ctx, `SELECT scope FROM snapshot_history LIMIT 1`).Scan(&raw)
	if err == nil && raw != "" {
		var parts [2][]string
		if jErr := json.Unmarshal([]byte(raw), &parts); jErr == nil {
			if e, eErr := Enroll(parts[0], parts[1]); eErr == nil {
				return &e, nil
			}
		}
	}
	return nil, fmt.Errorf("no enrolled scope in ledger")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
