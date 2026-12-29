package vcto

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseCriteria(t *testing.T) {
	bare := `["one", "two", " three "]`
	got, err := parseCriteria(bare)
	if err != nil || len(got) != 3 || got[0] != "one" || got[2] != "three" {
		t.Fatalf("bare: %v %v", got, err)
	}

	fenced := "```json\n[\n  \"the thing works\",\n  \"a test covers it\"\n]\n```"
	if got, err = parseCriteria(fenced); err != nil || len(got) != 2 {
		t.Fatalf("fenced: %v %v", got, err)
	}

	prose := "Here you go:\n[\"a\", \"b\", \"c\"] — done."
	if got, err = parseCriteria(prose); err != nil || got[0] != "a" {
		t.Fatalf("prose: %v %v", got, err)
	}

	// Junk is an error, never a guessed rendering.
	for _, bad := range []string{"", "[]", `["only"]`, "not json", `["", "  "]`} {
		if _, err := parseCriteria(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}

	// Bounds: at most five items, each capped in length.
	long := strings.Repeat("x", 5*criteriaMaxRunes)
	items := make([]string, 0, 8)
	for range 8 {
		items = append(items, long)
	}
	out, err := parseCriteria(`["` + strings.Join(items, `","`) + `"]`)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != criteriaMax {
		t.Fatalf("got %d items, want %d", len(out), criteriaMax)
	}
	for _, item := range out {
		if r := []rune(item); len(r) != criteriaMaxRunes {
			t.Fatalf("item unbounded: %d", len(r))
		}
	}
}

func TestNewEnricherValidation(t *testing.T) {
	if _, err := NewEnricher("", "m", 0, ""); err == nil {
		t.Fatal("empty url accepted")
	}
	if _, err := NewEnricher("https://host/v1", "", 0, ""); err == nil {
		t.Fatal("empty model accepted")
	}
	if e, err := NewEnricher("https://host/v1/", "m", 0, ""); err != nil || e.maxTokens != enrichDefaultTokens || strings.HasSuffix(e.url, "/") {
		t.Fatalf("defaults: %v %v", e, err)
	}
}

// TestCriteriaSendsAPIKey pins the argument order at the NewOpenAI call
// site: the key must land in the Authorization header, not the provider
// id slot. A keyless enricher must send no bearer credential.
func TestCriteriaSendsAPIKey(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"[\\\"alpha\\\", \\\"beta\\\"]\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	e := &Enricher{url: srv.URL, model: "m", maxTokens: 50, apiKey: "test-key"}
	got, err := e.Criteria(context.Background(), "title", "desc", "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "alpha" {
		t.Fatalf("criteria: %v", got)
	}
	if gotAuth != "Bearer test-key" {
		t.Fatalf("authorization header: %q", gotAuth)
	}
	gotAuth = ""
	e = &Enricher{url: srv.URL, model: "m", maxTokens: 50}
	if _, err := e.Criteria(context.Background(), "title", "desc", "o/r"); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "" {
		t.Fatalf("keyless enricher sent authorization: %q", gotAuth)
	}
}

func TestCriteria(t *testing.T) {
	e := &Enricher{url: "https://spark.test/v1", model: "m", maxTokens: 50}
	if _, err := e.Criteria(context.Background(), "  ", "d", "o/r"); err == nil || !strings.Contains(err.Error(), "non-empty issue title") {
		t.Fatalf("empty title: %v", err)
	}
	if _, err := parseCriteria(`[`); err == nil || !strings.Contains(err.Error(), "not a JSON array") {
		t.Fatalf("unterminated array: %v", err)
	}
	// The section temper appends must itself satisfy the criteria detector it
	// later gates on, including after any Markdown rename of the bullets.
	if !hasAcceptanceCriteria("## Doing\nBody" + criteriaSection([]string{"works", "covered"})) {
		t.Fatal("appended section does not satisfy hasAcceptanceCriteria")
	}
}
