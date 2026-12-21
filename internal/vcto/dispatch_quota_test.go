package vcto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func TestHermesDispatchQuota(t *testing.T) {
	now := time.Date(2026, 11, 18, 6, 0, 0, 0, time.UTC)
	const data = `{"fetched_at":"2026-11-18T05:55:00Z","providers":{"cursor":{"windows":[{"used_percent":20,"reset_at":"2026-11-19T00:00:00Z"},{"used_percent":100,"reset_at":"2026-11-22T00:00:00Z"}]},"openai-codex":{"windows":[{"used_percent":43.2,"reset_at":"2026-11-19T00:00:00Z"}]},"anthropic":{"unavailable_reason":"no-credentials"},"old":{"details":["stale cached data"],"windows":[{"used_percent":5,"reset_at":"2026-11-19T00:00:00Z"}]},"unknown":{"windows":[{"used_percent":null,"reset_at":"2026-11-19T00:00:00Z"}]}}}`
	var snapshot hermesQuotaSnapshot
	if err := json.Unmarshal([]byte(data), &snapshot); err != nil {
		t.Fatal(err)
	}
	q := DispatchQuota{snapshot: snapshot}
	full := 100
	for _, tc := range []struct{ key, reason string }{{"missing", "Hermes quota is unavailable or unmetered"}, {"anthropic", "Hermes quota is unavailable or unmetered"}, {"old", "Hermes provider reading is stale"}, {"unknown", "Hermes quota window is unknown or needs refresh"}, {"", "no Hermes quota entry configured"}} {
		w := WorkerStatus{HermesQuotaKey: tc.key, Quotas: []QuotaWindow{{RemainingPercent: &full}}}
		q.apply(&w, now)
		if len(w.Quotas) != 0 || w.quotaReason != tc.reason {
			t.Fatalf("%q: got %+v", tc.key, w)
		}
	}
	w := WorkerStatus{HermesQuotaKey: "openai-codex"}
	q.apply(&w, now)
	if len(w.Quotas) != 1 || *w.Quotas[0].RemainingPercent != 56 {
		t.Fatalf("unexpected quota %+v", w)
	}
	q.apply(&w, now.Add(15*time.Minute))
	if len(w.Quotas) != 0 || w.quotaReason != "Hermes quota cache is missing or stale" {
		t.Fatalf("unexpected expired quota %+v", w)
	}
	fixture := `{"request":{"repo":"demo/api","role":"build"},"workers":[{"id":"cursor","identity":"c","agent":"cursor","provider":"cursor","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2026-11-18T05:59:00Z","valid_for_seconds":300,"capacity":1,"hermes_quota_key":"cursor"},{"id":"codex","identity":"x","agent":"codex","provider":"openai","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2026-11-18T05:59:00Z","valid_for_seconds":300,"capacity":1,"hermes_quota_key":"openai-codex"}]}`
	d, err := ReadDispatchPreviewWithQuota(strings.NewReader(fixture), config.Defaults(), now, q)
	if err != nil || d.Selected == nil || d.Selected.Worker != "codex" || d.Checks[1].Reason != "quota exhausted until 2026-11-22T00:00:00Z" {
		t.Fatalf("unexpected routing %+v %v", d, err)
	}
}

func TestOpenCodeAndOMPNeedNoHermesQuota(t *testing.T) {
	now := time.Date(2026, 11, 23, 7, 0, 0, 0, time.UTC)
	for _, key := range []string{"opencode", "omp"} {
		w := WorkerStatus{ID: key, Agent: key, Provider: key, HermesQuotaKey: key}
		DispatchQuota{}.apply(&w, now)
		if w.quotaReason != "" || len(w.Quotas) != 1 || w.Quotas[0].RemainingPercent == nil || *w.Quotas[0].RemainingPercent != 100 {
			t.Fatalf("%s quota: %+v %q", key, w.Quotas, w.quotaReason)
		}
		pool, err := launchPool(dispatchInput{Workers: []WorkerStatus{w}}, DispatchQuota{}, key, now)
		if err != nil || len(pool) != 1 || pool[0].ID != key {
			t.Fatalf("%s pool: %v %+v", key, err, pool)
		}
	}
}
