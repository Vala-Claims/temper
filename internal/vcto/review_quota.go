package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// DefaultReviewProviderOrder is the preference when quotas tie.
var DefaultReviewProviderOrder = []string{"ollama-cloud", "openai", "cursor", "claude"}

// reviewProviderKey maps a review provider name to the Hermes quota key.
func reviewProviderKey(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "ollama-cloud", "ollama":
		return "ollama"
	case "openai", "openai-codex", "codex":
		return "openai-codex"
	case "cursor":
		return "cursor"
	case "claude", "anthropic":
		return "anthropic"
	case "spark", "dgx-spark":
		return "spark"
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

// quotaRemaining returns the lowest remaining% across windows for one provider.
// Returns remaining, true if available; otherwise -1, false.
func quotaRemaining(q DispatchQuota, provider string, now time.Time) (int, bool) {
	key := reviewProviderKey(provider)
	if key == "spark" || key == "omp" {
		// Spark and OMP harness are always considered available as fallback.
		return 100, true
	}
	if q.snapshot.Providers == nil {
		return -1, false
	}
	p, ok := q.snapshot.Providers[key]
	if !ok {
		// Try the raw provider name as fallback.
		p, ok = q.snapshot.Providers[provider]
		if !ok {
			return -1, false
		}
	}
	if p.Unavailable != "" || len(p.Windows) == 0 {
		return -1, false
	}
	for _, d := range p.Details {
		if strings.Contains(strings.ToLower(d), "stale") {
			return -1, false
		}
	}
	if q.snapshot.FetchedAt.IsZero() || q.snapshot.FetchedAt.After(now) || now.Sub(q.snapshot.FetchedAt) >= hermesQuotaMaxAge {
		return -1, false
	}
	headroom := 100
	for _, w := range p.Windows {
		if w.Used == nil || *w.Used < 0 || *w.Used > 100 || !w.Reset.After(now) {
			return -1, false
		}
		remaining := int(math.Floor(100 - *w.Used))
		if remaining < 0 {
			remaining = 0
		}
		if remaining < headroom {
			headroom = remaining
		}
	}
	return headroom, true
}

// SelectReviewProviderFromQuota picks the best review provider by quota remaining
// from a DispatchQuota snapshot. Precedence: highest remaining% among configured
// order (default ollama-cloud > openai > cursor > claude). If all are ≤5%
// or unavailable, falls back to "spark".
func SelectReviewProviderFromQuota(q DispatchQuota, order []string, now time.Time) (string, int) {
	if len(order) == 0 {
		order = DefaultReviewProviderOrder
	}
	best := ""
	bestRem := -1
	for _, provider := range order {
		rem, ok := quotaRemaining(q, provider, now)
		if !ok {
			continue
		}
		if rem > bestRem {
			bestRem = rem
			best = provider
		}
	}
	if best == "" || bestRem <= 5 {
		return "spark", bestRem
	}
	return best, bestRem
}

// --- Batch 1: map-based provider quota reader/selector for runner ---

const (
	ReviewProviderOllamaCloud = "ollama-cloud"
	ReviewProviderOpenAI      = "openai"
	ReviewProviderCursor      = "cursor"
	ReviewProviderClaude      = "claude"
	ReviewProviderOMP         = "omp"
	ReviewProviderSpark       = "spark"
)

var ReviewProviders = []string{
	ReviewProviderOllamaCloud,
	ReviewProviderOpenAI,
	ReviewProviderCursor,
	ReviewProviderClaude,
	ReviewProviderOMP,
	ReviewProviderSpark,
}

var hermesToReview = map[string]string{
	"ollama":       ReviewProviderOllamaCloud,
	"ollama-cloud": ReviewProviderOllamaCloud,
	"openai":       ReviewProviderOpenAI,
	"openai-codex": ReviewProviderOpenAI,
	"codex":        ReviewProviderOpenAI,
	"cursor":       ReviewProviderCursor,
	"anthropic":    ReviewProviderClaude,
	"claude":       ReviewProviderClaude,
	"omp":          ReviewProviderOMP,
	"spark":        ReviewProviderSpark,
	"dgx-spark":    ReviewProviderSpark,
}

var (
	reviewQuotaCache    map[string]int
	reviewQuotaCachedAt time.Time
	reviewQuotaMu       sync.Mutex
	reviewQuotaTTL      = 60 * time.Second
)

// ReadProviderQuotas execs `hermes quota status --cached --json` and returns
// remaining% per review provider (0-100). Unavailable/missing/stale -> 0.
// Results are cached 60s in memory. On exec/parse failure an error is
// returned; caller should fallback to spark.
func ReadProviderQuotas(ctx context.Context) (map[string]int, error) {
	reviewQuotaMu.Lock()
	if reviewQuotaCache != nil && time.Since(reviewQuotaCachedAt) < reviewQuotaTTL {
		cpy := cloneQuotas(reviewQuotaCache)
		reviewQuotaMu.Unlock()
		return cpy, nil
	}
	reviewQuotaMu.Unlock()

	quotas, err := readProviderQuotasUncached(ctx)
	if err != nil {
		return quotas, err
	}
	reviewQuotaMu.Lock()
	reviewQuotaCache = cloneQuotas(quotas)
	reviewQuotaCachedAt = time.Now()
	reviewQuotaMu.Unlock()
	return cloneQuotas(quotas), nil
}

func readProviderQuotasUncached(ctx context.Context) (map[string]int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "hermes", "quota", "status", "--cached", "--json")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return emptyReviewQuotas(), err
	}
	if err = cmd.Start(); err != nil {
		return emptyReviewQuotas(), fmt.Errorf("start hermes quota: %w", err)
	}
	const max = 1 << 20
	data, readErr := io.ReadAll(io.LimitReader(stdout, max+1))
	if readErr != nil || len(data) > max {
		_ = cmd.Wait()
		if readErr != nil {
			return emptyReviewQuotas(), fmt.Errorf("read hermes quota: %w", readErr)
		}
		return emptyReviewQuotas(), fmt.Errorf("hermes quota response too large")
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return emptyReviewQuotas(), fmt.Errorf("hermes quota status failed: %w", err)
	}
	if idx := strings.Index(string(data), "{"); idx > 0 {
		data = data[idx:]
	}
	quotas, err := parseReviewQuotas(data)
	if err != nil {
		return emptyReviewQuotas(), err
	}
	return quotas, nil
}

func emptyReviewQuotas() map[string]int {
	m := make(map[string]int, len(ReviewProviders))
	for _, p := range ReviewProviders {
		m[p] = 0
	}
	return m
}

func cloneQuotas(m map[string]int) map[string]int {
	c := make(map[string]int, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

func parseReviewQuotas(data []byte) (map[string]int, error) {
	var snapshot hermesQuotaSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return emptyReviewQuotas(), fmt.Errorf("invalid hermes quota JSON: %w", err)
	}
	if snapshot.Providers == nil {
		return emptyReviewQuotas(), fmt.Errorf("invalid hermes quota JSON: missing providers")
	}
	out := emptyReviewQuotas()
	for hKey, prov := range snapshot.Providers {
		canonical, ok := hermesToReview[strings.ToLower(hKey)]
		if !ok {
			continue
		}
		remaining := quotaRemainingForMap(prov)
		if existing, seen := out[canonical]; !seen || remaining > existing {
			out[canonical] = remaining
		}
	}
	return out, nil
}

func quotaRemainingForMap(p hermesQuotaProvider) int {
	if strings.TrimSpace(p.Unavailable) != "" {
		return 0
	}
	if len(p.Windows) == 0 {
		return 0
	}
	for _, d := range p.Details {
		if strings.Contains(strings.ToLower(d), "stale") {
			return 0
		}
	}
	maxUsed := -1.0
	for _, w := range p.Windows {
		if w.Used == nil {
			return 0
		}
		if *w.Used < 0 || *w.Used > 100 {
			return 0
		}
		if *w.Used > maxUsed {
			maxUsed = *w.Used
		}
	}
	if maxUsed < 0 {
		return 0
	}
	remaining := int(math.Floor(100 - maxUsed))
	if remaining < 0 {
		remaining = 0
	}
	if remaining > 100 {
		remaining = 100
	}
	return remaining
}

// SelectReviewProvider picks the best review provider by highest remaining%.
// Providers at <=5% are ineligible. Empty/nil quotas -> spark. Ties broken by
// preferredOrder, then default precedence ollama-cloud > openai > cursor > claude.
// OMP uses Spark as its DGX default, so empty quotas (no quota data) fall back to spark
// (which runner-omp with provider spark can serve).
func SelectReviewProvider(quotas map[string]int, preferredOrder []string) string {
	if len(quotas) == 0 {
		return ReviewProviderSpark
	}
	orderIdx := map[string]int{}
	for i, p := range preferredOrder {
		if _, ok := orderIdx[p]; !ok {
			orderIdx[p] = i
		}
	}
	defaultPrecedence := map[string]int{
		ReviewProviderOllamaCloud: 0,
		ReviewProviderOpenAI:      1,
		ReviewProviderCursor:      2,
		ReviewProviderClaude:      3,
	}
	candidates := []string{
		ReviewProviderOllamaCloud,
		ReviewProviderOpenAI,
		ReviewProviderCursor,
		ReviewProviderClaude,
	}
	best := ""
	bestRemaining := -1
	bestTie := 1 << 30
	for _, id := range candidates {
		rem, ok := quotas[id]
		if !ok {
			rem = 0
		}
		if rem <= 5 {
			continue
		}
		tie := 1 << 30
		if idx, ok := orderIdx[id]; ok {
			tie = idx
		} else if p, ok := defaultPrecedence[id]; ok {
			tie = 100 + p
		}
		if rem > bestRemaining || (rem == bestRemaining && tie < bestTie) {
			best = id
			bestRemaining = rem
			bestTie = tie
		}
	}
	if best == "" {
		return ReviewProviderSpark
	}
	return best
}
