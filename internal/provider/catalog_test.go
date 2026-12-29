package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
)

func TestCatalogMergesAndSorts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"models":[{"name":"llama3.2"},{"name":"deepseek-v4.1-flash"}]}`))
	}))
	t.Cleanup(srv.Close)
	cfg := config.Defaults()
	cfg.Providers["ollama"] = config.Provider{Type: "ollama", URL: srv.URL}
	st := Status{
		Candidates: []Candidate{
			{ID: "ollama", Type: "ollama", Usable: true},
			{ID: "dead", Usable: false},
		},
		Best: "ollama",
	}
	got := Catalog(context.Background(), cfg, st)
	if len(got) != 2 {
		t.Fatalf("want two entries, got %+v", got)
	}
	// Sorted by model within the provider; the DefaultModel for ollama is
	// llama3.2, so exactly that entry carries the default flag.
	if got[0].Model != "deepseek-v4.1-flash" || got[1].Model != "llama3.2" || !got[1].Default {
		t.Fatalf("unexpected catalog: %+v", got)
	}
	for _, e := range got {
		if e.Provider != "ollama" {
			t.Fatalf("unusable candidate leaked: %+v", e)
		}
	}
}
