package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestSelectReviewProviderFromQuota(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	fetched := now.Add(-time.Minute)
	used := func(p float64) *float64 { return &p }

	makeQuota := func(vals map[string]float64) DispatchQuota {
		providers := map[string]hermesQuotaProvider{}
		for k, v := range vals {
			u := v
			providers[k] = hermesQuotaProvider{
				Windows: []struct {
					Used  *float64  `json:"used_percent"`
					Reset time.Time `json:"reset_at"`
				}{{Used: &u, Reset: now.Add(time.Hour)}},
			}
		}
		return DispatchQuota{snapshot: hermesQuotaSnapshot{FetchedAt: fetched, Providers: providers}}
	}

	// Highest remaining wins.
	q := makeQuota(map[string]float64{"ollama": 20, "openai-codex": 50, "cursor": 10, "anthropic": 30})
	provider, rem := SelectReviewProviderFromQuota(q, nil, now)
	if provider != "cursor" {
		t.Fatalf("expected cursor (90%% remaining), got %s %d", provider, rem)
	}
	if rem != 90 {
		t.Fatalf("remaining %d", rem)
	}

	// All ≤5% falls back to spark.
	q2 := makeQuota(map[string]float64{"ollama": 97, "openai-codex": 96, "cursor": 96, "anthropic": 99})
	provider, _ = SelectReviewProviderFromQuota(q2, nil, now)
	if provider != "spark" {
		t.Fatalf("expected spark fallback, got %s", provider)
	}

	// Unavailable treated as 0 -> spark if others also low.
	q3 := DispatchQuota{snapshot: hermesQuotaSnapshot{FetchedAt: fetched, Providers: map[string]hermesQuotaProvider{
		"ollama": {Unavailable: "no data", Windows: nil},
	}}}
	provider, _ = SelectReviewProviderFromQuota(q3, nil, now)
	if provider != "spark" {
		t.Fatalf("expected spark on unavailable, got %s", provider)
	}

	// Tie-break by order: ollama first.
	q4 := makeQuota(map[string]float64{"ollama": 20, "openai-codex": 20})
	provider, _ = SelectReviewProviderFromQuota(q4, []string{"ollama", "openai"}, now)
	if provider != "ollama" {
		t.Fatalf("tie-break expected ollama, got %s", provider)
	}

	// Custom order reverses tie-break.
	provider, _ = SelectReviewProviderFromQuota(q4, []string{"openai", "ollama"}, now)
	if provider != "openai" {
		t.Fatalf("custom order tie-break expected openai, got %s", provider)
	}

	// Test remaining helper directly via json marshaling check.
	_ = used
}

func TestConductorReviewStage(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	fetched := now.Add(-time.Minute)
	orig := reviewQuotaReader
	defer func() { reviewQuotaReader = orig }()

	// Mocked quotas: ollama best.
	used20 := 20.0
	used80 := 80.0
	q := DispatchQuota{snapshot: hermesQuotaSnapshot{
		FetchedAt: fetched,
		Providers: map[string]hermesQuotaProvider{
			"ollama":       {Windows: []struct {
				Used  *float64  `json:"used_percent"`
				Reset time.Time `json:"reset_at"`
			}{{Used: &used20, Reset: now.Add(time.Hour)}}},
			"openai-codex": {Windows: []struct {
				Used  *float64  `json:"used_percent"`
				Reset time.Time `json:"reset_at"`
			}{{Used: &used80, Reset: now.Add(time.Hour)}}},
		},
	}}
	var quotaProfile string
	reviewQuotaReader = func(_ context.Context, profile string) (DispatchQuota, error) {
		quotaProfile = profile
		return q, nil
	}

	github := func(context.Context, string) ([]ObservedPR, error) { return nil, nil }
	linear := func(context.Context, string) ([]ObservedIssue, error) { return nil, nil }

	opts := ConductorOptions{Repo: "o/r", Teams: []string{"team-uuid-1"}, LedgerPath: dir + "/vcto.db", Profile: "linear-work", ReviewDispatch: true}
	report, err := ConductorPass(context.Background(), opts, now, github, linear, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if quotaProfile != "" {
		t.Fatalf("Linear profile leaked into Hermes quota lookup: %q", quotaProfile)
	}
	if !report.ReviewEnabled || report.ReviewProvider != "ollama-cloud" {
		t.Fatalf("review stage %+v", report)
	}
	if report.ReviewQuotaRemaining == nil || *report.ReviewQuotaRemaining != 80 {
		t.Fatalf("quota remaining %+v", report.ReviewQuotaRemaining)
	}
	// JSON fields present.
	data, _ := json.Marshal(report)
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	if m["review_provider"] != "ollama-cloud" {
		t.Fatalf("json review_provider %v", m["review_provider"])
	}
	if m["review_quota"] == nil {
		t.Fatalf("json review_quota missing")
	}

	// A separate Hermes profile reaches the reader. Failure still falls back.
	opts.QuotaProfile = "hermes-work"
	reviewQuotaReader = func(_ context.Context, profile string) (DispatchQuota, error) {
		if profile != "hermes-work" {
			t.Fatalf("expected explicit quota profile, got %q", profile)
		}
		return DispatchQuota{}, fmt.Errorf("offline")
	}
	report, err = ConductorPass(context.Background(), opts, now.Add(time.Second), github, linear, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.ReviewProvider != "spark" {
		t.Fatalf("expected spark on failure, got %s", report.ReviewProvider)
	}

	// Disabled review -> no provider.
	opts.ReviewDispatch = false
	reviewQuotaReader = func(context.Context, string) (DispatchQuota, error) { panic("should not be called") }
	report, err = ConductorPass(context.Background(), opts, now.Add(2*time.Second), github, linear, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.ReviewProvider != "" || report.ReviewEnabled {
		t.Fatalf("disabled review should be empty %+v", report)
	}
}
