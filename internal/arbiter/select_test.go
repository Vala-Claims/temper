package arbiter

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
)

func TestSelectIgnoresUnusableMLX(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")

	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"version":"0.33.3"}`))
	}))
	t.Cleanup(ollama.Close)
	mlx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"API key required"}}`))
	}))
	t.Cleanup(mlx.Close)

	cfg := config.Defaults()
	o := cfg.Providers["ollama"]
	o.URL = ollama.URL
	cfg.Providers["ollama"] = o
	m := cfg.Providers["local-mlx"]
	m.URL = mlx.URL
	cfg.Providers["local-mlx"] = m
	cfg.Arbiter.Policies = []config.Policy{{
		Prefer: config.PolicyPrefer{Provider: "local-mlx", Model: "local"},
	}}

	d := Select(cfg, "", "", "")
	if d.Selected.Provider == "local-mlx" {
		t.Fatalf("should not pick local-mlx: %+v", d)
	}
	if d.Selected.Provider != "ollama" {
		t.Fatalf("got %s reasons=%v", d.Selected.Provider, d.Reasons)
	}
}

func TestSelectKeepsExplicitProvider(t *testing.T) {
	cfg := config.Defaults()
	d := Select(cfg, "native", "openai", "gpt-6.3-astra")
	if d.Selected.Provider != "openai" {
		t.Fatalf("%s", d.Selected.Provider)
	}
}

func TestScoredCandidatesRanks(t *testing.T) {
	cfg := config.Defaults()
	cfg.Temper.Preference.LocalFirst = true
	st := provider.Status{
		Candidates: []provider.Candidate{
			{ID: "plain", Usable: true},
			{ID: "ollama", Usable: true, HasKey: true, Live: true},
		},
		Best: "ollama",
	}
	d := SelectWithStatus(cfg, "native", "", "", st)
	if len(d.Considered) != 2 || d.Considered[0].Provider != "ollama" {
		t.Fatalf("best/local/keyed provider should rank first: %+v", d.Considered)
	}
	if d.Considered[0].Score <= d.Considered[1].Score {
		t.Fatalf("scores not descending: %+v", d.Considered)
	}
	if d.Selected.Score != d.Considered[0].Score {
		t.Fatalf("selected score should mirror its considered entry: %+v", d)
	}
}

func TestSelectRankingStartsWithSelectedProvider(t *testing.T) {
	cfg := config.Defaults()
	st := provider.Status{Candidates: []provider.Candidate{
		{ID: "openai", Usable: true, HasKey: true, Live: true},
		{ID: "anthropic", Usable: true, HasKey: true, Live: true},
		{ID: "ollama", Usable: true},
	}}
	d := SelectWithStatus(cfg, "", "openai", "", st)
	if len(d.Considered) == 0 || d.Considered[0].Provider != "openai" {
		t.Fatalf("ranking must start with selected: %+v", d.Considered)
	}
	if d.Selected.Score != d.Considered[0].Score {
		t.Fatalf("selected score %v != top %v", d.Selected.Score, d.Considered[0].Score)
	}
}
