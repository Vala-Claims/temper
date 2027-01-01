package arbiter

import (
	"strings"
	"sync"
	"time"
)

// Price is one model's prompt and completion USD-per-token rates.
type Price struct {
	Prompt     float64 `json:"prompt_usd_per_token"`
	Completion float64 `json:"completion_usd_per_token"`
	Estimate   bool    `json:"estimate,omitempty"`
}

// LocalPrice is the zero rate for self-hosted models.
var LocalPrice = Price{}

// priceTable prices prompt and completion tokens separately by provider
// and model. Keys are provider + "/" + model; a provider-only key prices
// every model of that provider. Unknown ids fall back to EstimatePrice.
var priceTable = map[string]Price{
	"ollama":                      LocalPrice,
	"ollama-cloud":                {Prompt: 0.0000005, Completion: 0.0000005},
	"openai":                      {Prompt: 0.000002, Completion: 0.000008},
	"openai/gpt-5":                {Prompt: 0.00000125, Completion: 0.00001},
	"anthropic":                   {Prompt: 0.000003, Completion: 0.000015},
	"anthropic/claude-sonnet-4-5": {Prompt: 0.000003, Completion: 0.000015},
	"gemini":                      {Prompt: 0.00000025, Completion: 0.00000025},
	"openrouter":                  {Prompt: 0.000002, Completion: 0.000008},
	"spark":                       LocalPrice,
	"local-mlx":                   LocalPrice,
}

// EstimatePrice is the flat fallback for models with no known price.
var EstimatePrice = Price{Prompt: 0.000002, Completion: 0.000002, Estimate: true}

// PriceFor resolves the price for provider+model: exact key, then
// provider-only, then EstimatePrice.
func PriceFor(provider, model string) Price {
	if provider != "" && model != "" {
		if p, ok := priceTable[provider+"/"+model]; ok {
			return p
		}
	}
	if provider != "" {
		if p, ok := priceTable[provider]; ok {
			return p
		}
	}
	return EstimatePrice
}

// CostUSD prices prompt and completion tokens at separate rates.
func CostUSD(prompt, completion int, p Price) float64 {
	return float64(prompt)*p.Prompt + float64(completion)*p.Completion
}

// ProviderStats accumulates cost/latency accounting for one provider.
type ProviderStats struct {
	Calls            int           `json:"calls"`
	PromptTokens     int           `json:"prompt_tokens"`
	CompletionTokens int           `json:"completion_tokens"`
	Errors           int           `json:"errors"`
	Latency          time.Duration `json:"latency_ns"`
}

// CostUSD prices the accumulated tokens at the flat EstimatePrice.
func (s ProviderStats) CostUSD() float64 {
	return CostUSD(s.PromptTokens, s.CompletionTokens, EstimatePrice)
}

// Ledger accumulates per-provider cost/latency accounting over a run.
type Ledger struct {
	mu         sync.Mutex
	byProvider map[string]*ProviderStats
	order      []string
}

// Observe records one provider call: token usage, latency, and whether the
// call itself failed (tool/eval failures are not provider errors).
func (l *Ledger) Observe(prov, model string, prompt, completion int, latency time.Duration, err error) {
	if prov == "" {
		return
	}
	key := prov
	if model != "" {
		key = prov + "/" + model
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byProvider == nil {
		l.byProvider = map[string]*ProviderStats{}
	}
	s, ok := l.byProvider[key]
	if !ok {
		s = &ProviderStats{}
		l.byProvider[key] = s
		l.order = append(l.order, key)
	}
	s.Calls++
	s.PromptTokens += prompt
	s.CompletionTokens += completion
	s.Latency += latency
	if err != nil {
		s.Errors++
	}
}

// CostUSDFor prices prompt+completion tokens at the provider's own rate,
// falling back to the flat heuristic for unlisted ids.
// Summary returns a copy of per-provider stats in first-observed order.
func (l *Ledger) Summary() []NamedStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []NamedStats
	for _, name := range l.order {
		if s, ok := l.byProvider[name]; ok {
			prov, model, _ := strings.Cut(name, "/")
			out = append(out, NamedStats{
				Provider: prov,
				Model:    model,

				Stats:    *s,
				Cost:     CostUSD(s.PromptTokens, s.CompletionTokens, PriceFor(prov, model)),
				Estimate: PriceFor(prov, model).Estimate,
			})
		}
	}
	return out
}

// Totals sums every provider's stats.
func (l *Ledger) Totals() ProviderStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	var t ProviderStats
	for _, s := range l.byProvider {
		t.Calls += s.Calls
		t.PromptTokens += s.PromptTokens
		t.CompletionTokens += s.CompletionTokens
		t.Errors += s.Errors
		t.Latency += s.Latency
	}
	return t
}

// NamedStats pairs a provider id with its accumulated stats for events.
// Cost is priced at the provider's own rate; Stats.CostUSD stays the flat
// heuristic for callers that want a single comparable number.
type NamedStats struct {
	Provider string        `json:"provider"`
	Model    string        `json:"model,omitempty"`
	Stats    ProviderStats `json:"stats"`
	Cost     float64       `json:"cost_usd"`
	Estimate bool          `json:"estimate,omitempty"`
}
