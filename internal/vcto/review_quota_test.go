package vcto

import (
	"encoding/json"
	"testing"
)

func TestSelectReviewProviderMap(t *testing.T) {
	tests := []struct {
		name           string
		quotas         map[string]int
		order          []string
		want           string
	}{
		{"highest wins", map[string]int{"ollama-cloud": 90, "openai": 70, "cursor": 50, "claude": 40}, nil, "ollama-cloud"},
		{"openai highest", map[string]int{"ollama-cloud": 30, "openai": 80, "cursor": 20, "claude": 10}, nil, "openai"},
		{"fallback all low", map[string]int{"ollama-cloud": 5, "openai": 5, "cursor": 3, "claude": 0}, nil, "spark"},
		{"fallback empty", map[string]int{}, nil, "spark"},
		{"fallback nil", nil, nil, "spark"},
		{"fallback unavailable treated as 0", map[string]int{"ollama-cloud": 0, "openai": 0, "cursor": 0, "claude": 0}, nil, "spark"},
		{"tie break by preferredOrder", map[string]int{"ollama-cloud": 50, "openai": 50, "cursor": 50, "claude": 50}, []string{"cursor", "ollama-cloud", "openai", "claude"}, "cursor"},
		{"tie break default precedence", map[string]int{"ollama-cloud": 50, "openai": 50, "cursor": 50, "claude": 50}, nil, "ollama-cloud"},
		{"excludes local providers", map[string]int{"ollama-cloud": 10, "openai": 0, "cursor": 0, "claude": 0, "ollama": 99, "local-mlx": 99}, nil, "ollama-cloud"},
		{"ignores spark in selection unless fallback", map[string]int{"ollama-cloud": 80, "spark": 100}, nil, "ollama-cloud"},
		{"429 case all exhausted fallback", map[string]int{"ollama-cloud": 1, "openai": 2, "cursor": 0, "claude": 0}, nil, "spark"},
		{"one eligible above threshold", map[string]int{"ollama-cloud": 0, "openai": 0, "cursor": 6, "claude": 0}, nil, "cursor"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SelectReviewProvider(tc.quotas, tc.order)
			if got != tc.want {
				t.Fatalf("SelectReviewProvider(%v, %v) = %q, want %q", tc.quotas, tc.order, got, tc.want)
			}
		})
	}
}

func TestParseReviewQuotas(t *testing.T) {
	// Fixture covers unavailable, stale, and normal windows.
	const fixture = `{
		"fetched_at":"2026-12-16T12:00:00Z",
		"providers":{
			"ollama":{"windows":[{"used_percent":0,"reset_at":"2026-12-17T00:00:00Z"},{"used_percent":10,"reset_at":"2026-12-21T00:00:00Z"}]},
			"openai-codex":{"windows":[{"used_percent":95,"reset_at":"2026-12-17T00:00:00Z"}]},
			"cursor":{"unavailable_reason":"auth-failed","windows":[]},
			"anthropic":{"details":["stale cached data"],"windows":[{"used_percent":5,"reset_at":"2026-12-17T00:00:00Z"}]},
			"spark":{"windows":[{"used_percent":20,"reset_at":"2026-12-17T00:00:00Z"}]}
		}
	}`
	quotas, err := parseReviewQuotas([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	if quotas["ollama-cloud"] != 90 {
		t.Fatalf("ollama-cloud remaining = %d, want 90 (min remaining across windows)", quotas["ollama-cloud"])
	}
	if quotas["openai"] != 5 {
		t.Fatalf("openai remaining = %d, want 5", quotas["openai"])
	}
	if quotas["cursor"] != 0 {
		t.Fatalf("cursor unavailable should be 0, got %d", quotas["cursor"])
	}
	if quotas["claude"] != 0 {
		t.Fatalf("claude stale should be 0, got %d", quotas["claude"])
	}
	if quotas["spark"] != 80 {
		t.Fatalf("spark remaining = %d, want 80", quotas["spark"])
	}
	// Selection from this fixture: ollama-cloud 90 vs openai 5 (at threshold) -> ollama-cloud
	if got := SelectReviewProvider(quotas, nil); got != "ollama-cloud" {
		t.Fatalf("selection = %q, want ollama-cloud", got)
	}

	// 429 scenario: all high used_percent -> fallback to spark
	const exhaustedFixture = `{
		"fetched_at":"2026-12-16T12:00:00Z",
		"providers":{
			"ollama":{"windows":[{"used_percent":99,"reset_at":"2026-12-17T00:00:00Z"}]},
			"openai-codex":{"windows":[{"used_percent":98,"reset_at":"2026-12-17T00:00:00Z"}]},
			"cursor":{"windows":[{"used_percent":97,"reset_at":"2026-12-17T00:00:00Z"}]},
			"anthropic":{"windows":[{"used_percent":99,"reset_at":"2026-12-17T00:00:00Z"}]}
		}
	}`
	q2, err := parseReviewQuotas([]byte(exhaustedFixture))
	if err != nil {
		t.Fatal(err)
	}
	if got := SelectReviewProvider(q2, nil); got != "spark" {
		t.Fatalf("exhausted selection = %q, want spark", got)
	}

	// Unavailable/missing: only ollama present
	const partialFixture = `{"fetched_at":"2026-12-16T12:00:00Z","providers":{"ollama":{"windows":[{"used_percent":50,"reset_at":"2026-12-17T00:00:00Z"}]}}}`
	q3, err := parseReviewQuotas([]byte(partialFixture))
	if err != nil {
		t.Fatal(err)
	}
	if q3["openai"] != 0 || q3["cursor"] != 0 || q3["claude"] != 0 {
		t.Fatalf("missing providers should be 0, got %+v", q3)
	}

	// Ensure valid JSON shape still parses via DispatchQuota helper
	var snap hermesQuotaSnapshot
	if err := json.Unmarshal([]byte(fixture), &snap); err != nil {
		t.Fatal(err)
	}
	_ = snap
}
