package arbiter

import (
	"errors"
	"testing"
	"time"
)

func TestLedgerAccumulatesPerProvider(t *testing.T) {
	var l Ledger
	l.Observe("ollama", "", 10, 5, 100*time.Millisecond, nil)
	l.Observe("openai", "", 20, 10, 200*time.Millisecond, errors.New("boom"))
	l.Observe("ollama", "", 10, 5, 100*time.Millisecond, nil)
	l.Observe("", "", 99, 99, time.Second, nil) // untracked provider ignored

	sum := l.Summary()
	if len(sum) != 2 || sum[0].Provider != "ollama" || sum[1].Provider != "openai" {
		t.Fatalf("order %+v", sum)
	}
	if sum[0].Stats.Calls != 2 || sum[0].Stats.PromptTokens != 20 || sum[0].Stats.CompletionTokens != 10 {
		t.Fatalf("ollama %+v", sum[0].Stats)
	}
	if sum[0].Stats.Latency != 200*time.Millisecond {
		t.Fatalf("latency %v", sum[0].Stats.Latency)
	}
	if sum[1].Stats.Errors != 1 {
		t.Fatalf("openai %+v", sum[1].Stats)
	}
	if got := sum[0].Stats.CostUSD(); got != CostUSD(20, 10, EstimatePrice) {
		t.Fatalf("cost %v", got)
	}
	tot := l.Totals()
	if tot.Calls != 3 || tot.PromptTokens != 40 || tot.CompletionTokens != 20 || tot.Errors != 1 {
		t.Fatalf("totals %+v", tot)
	}
	if got := CostUSD(1_000_000, 0, EstimatePrice); got != 2.0 {
		t.Fatalf("rate %v", got)
	}
}

func TestPerProviderRates(t *testing.T) {
	var l Ledger
	l.Observe("spark", "", 1000, 1000, time.Millisecond, nil) // self-hosted: free
	l.Observe("anthropic", "", 1000, 1000, time.Millisecond, nil)
	l.Observe("mystery", "", 1000, 1000, time.Millisecond, nil) // unlisted: flat heuristic
	sum := l.Summary()
	if sum[0].Cost != 0 {
		t.Fatalf("spark should price free: %v", sum[0].Cost)
	}
	if sum[1].Cost <= sum[0].Cost {
		t.Fatalf("anthropic should cost more than spark: %v vs %v", sum[1].Cost, sum[0].Cost)
	}
	if sum[2].Cost != CostUSD(1000, 1000, EstimatePrice) {
		t.Fatalf("unlisted id should fall back to the flat rate: %v", sum[2].Cost)
	}
}

func approx(got, want float64) bool {
	d := got - want
	if d < 0 {
		d = -d
	}
	return d < 1e-12
}

func TestPriceForModelRatesAndEstimate(t *testing.T) {
	a, b := PriceFor("openai", "gpt-5"), PriceFor("anthropic", "claude-sonnet-4-5")
	if a.Prompt >= b.Prompt || a.Completion >= b.Completion {
		t.Fatalf("sonnet should be pricier: %+v %+v", a, b)
	}
	if got := CostUSD(1000, 1000, a); !approx(got, 0.01125) {
		t.Fatalf("gpt-5 1k/1k: %v", got)
	}
	if got := CostUSD(1000, 1000, b); !approx(got, 0.018) {
		t.Fatalf("sonnet 1k/1k: %v", got)
	}
	if p := PriceFor("ollama", "lfm2.5-2.6b"); p.Prompt != 0 || p.Completion != 0 || p.Estimate {
		t.Fatalf("local must be free, not estimate: %+v", p)
	}
	if p := PriceFor("mystery", "v9"); !p.Estimate || p.Prompt == 0 {
		t.Fatalf("unknown must be a non-zero estimate: %+v", p)
	}
	if p := PriceFor("openai", ""); p.Estimate {
		t.Fatalf("provider-only known price must not be estimate: %+v", p)
	}
}

func TestLedgerModelSwitchKeepsSeparateRates(t *testing.T) {
	var l Ledger
	l.Observe("openai", "gpt-5", 1000, 1000, time.Millisecond, nil)
	l.Observe("anthropic", "claude-sonnet-4-5", 1000, 1000, time.Millisecond, nil)
	sum := l.Summary()
	if len(sum) != 2 || sum[0].Provider != "openai" || sum[0].Model != "gpt-5" || sum[1].Provider != "anthropic" {
		t.Fatalf("switch must keep separate entries: %+v", sum)
	}
	if !approx(sum[0].Cost, 0.01125) || !approx(sum[1].Cost, 0.018) {
		t.Fatalf("per-model costs: %+v", sum)
	}
	if sum[0].Estimate || sum[1].Estimate {
		t.Fatalf("known models must not be estimates: %+v", sum)
	}
}
