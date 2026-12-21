package vcto

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
)

// TestAskCompletionFallsBackToChain proves the ask path is chain-aware: an
// explicit provider that is unusable falls through to the next usable id in
// arbiter escalation order, and the answer names the provider that answered.
func TestAskCompletionFallsBackToChain(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")

	spark := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"from spark\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	t.Cleanup(spark.Close)

	cfg := config.Defaults()
	cfg.Providers["ollama"] = config.Provider{Type: "ollama", URL: "http://127.0.0.1:1"}
	cfg.Providers["local-mlx"] = config.Provider{Type: "omlx", URL: "http://127.0.0.1:1"}
	cfg.Providers["spark"] = config.Provider{Type: "openai", URL: spark.URL, DefaultModel: "demo-model"}
	cfg.Arbiter.Escalation = []string{"spark"}

	answer, prov, model, err := AskCompletion(t.Context(), cfg, "ollama", "", "status?", AskFacts{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if answer != "from spark" {
		t.Fatalf("answer %q", answer)
	}
	if prov != "spark" || model != "demo-model" {
		t.Fatalf("chain winner: %s/%s", prov, model)
	}
}

// TestAskCompletionExhaustedChain reports every skip reason when nothing answers.
func TestAskCompletionExhaustedChain(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")

	cfg := config.Defaults()
	cfg.Providers["ollama"] = config.Provider{Type: "ollama", URL: "http://127.0.0.1:1"}
	cfg.Providers["local-mlx"] = config.Provider{Type: "omlx", URL: "http://127.0.0.1:1"}

	_, _, _, err := AskCompletion(t.Context(), cfg, "", "", "status?", AskFacts{}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no provider answered") {
		t.Fatalf("expected exhausted chain, got %v", err)
	}
}