package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/config"
)

func deciderConfig(url string) config.Config {
	cfg := config.Defaults()
	cfg.VCTO.Decider = &config.VCTODecider{Kind: DeciderKindStrandsHTTP, URL: url, Checkpoint: "StrandsAgents/strands-decider-2B-qwen3.5-v1-2610"}
	return cfg
}

func mustDecider(url string) Decider {
	d, enabled, err := ResolveDecider(deciderConfig(url))
	if err != nil || !enabled {
		panic(fmt.Sprintf("fixture decider config: %+v %v", enabled, err))
	}
	return d
}

func TestResolveDecider(t *testing.T) {
	if _, enabled, err := ResolveDecider(config.Defaults()); err != nil || enabled {
		t.Fatalf("unconfigured decider is not disabled: %+v %v", enabled, err)
	}
	d, enabled, err := ResolveDecider(deciderConfig("http://127.0.0.1:8377"))
	if err != nil || !enabled || d.URL != "http://127.0.0.1:8377" {
		t.Fatalf("valid config did not resolve: %+v %v %v", d, enabled, err)
	}
	invalid := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{"kind", func() config.Config {
			c := config.Defaults()
			c.VCTO.Decider = &config.VCTODecider{Kind: "ollama", URL: "http://127.0.0.1:8377"}
			return c
		}(), "unknown vcto.decider kind"},
		{"empty-url", func() config.Config {
			c := config.Defaults()
			c.VCTO.Decider = &config.VCTODecider{Kind: DeciderKindStrandsHTTP}
			return c
		}(), "not a valid http(s) base URL"},
		{"scheme", deciderConfig("ftp://127.0.0.1:8377"), "not a valid http(s) base URL"},
		{"hostless", deciderConfig("http://"), "not a valid http(s) base URL"},
	}
	for _, c := range invalid {
		_, _, err := ResolveDecider(c.cfg)
		if err == nil {
			t.Errorf("invalid decider config (%s) was accepted", c.name)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("invalid decider config (%s) error lacks %q: %v", c.name, c.want, err)
		}
	}
}

// healthFixture serves one fixed /health body per handler config.
func healthFixture(t *testing.T, handler http.HandlerFunc) (string, func()) {
	t.Helper()
	server := httptest.NewServer(handler)
	return server.URL, server.Close
}

func TestProbeDeciderHealth(t *testing.T) {
	okURL, stop := healthFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","model":"strands-decider-2B","checkpoint":"StrandsAgents/strands-decider-2B-qwen3.5-v1-2610","base_model":"Qwen3.5-2B-Base","device":"mlx","temperature":1.37}`))
	})
	defer stop()
	health, err := ProbeDeciderHealth(context.Background(), mustDecider(okURL))
	if err != nil {
		t.Fatal(err)
	}
	if !health.Enabled || !health.Reachable || health.Status != "ok" || health.Device != "mlx" || health.BaseModel != "Qwen3.5-2B-Base" || health.Calibration != 1.37 || !health.CheckpointMatches {
		t.Fatalf("healthy probe decoded wrong: %+v", health)
	}

	mismatchURL, stop := healthFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","checkpoint":"other/checkpoint","device":"cpu"}`))
	})
	defer stop()
	if health, err := ProbeDeciderHealth(context.Background(), mustDecider(mismatchURL)); err != nil || health.Reachable != true || health.CheckpointMatches {
		t.Fatalf("checkpoint mismatch not reported: %+v %v", health, err)
	}

	errorURL, stop := healthFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"detail":"boom"}`))
	})
	defer stop()
	if health, err := ProbeDeciderHealth(context.Background(), mustDecider(errorURL)); err != nil || health.Reachable || !strings.Contains(health.Reason, "500") {
		t.Fatalf("error status not honest: %+v %v", health, err)
	}

	garbledURL, stop := healthFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	})
	defer stop()
	if health, err := ProbeDeciderHealth(context.Background(), mustDecider(garbledURL)); err != nil || health.Reachable || !strings.Contains(health.Reason, "not readable") {
		t.Fatalf("unreadable health body not honest: %+v %v", health, err)
	}

	if health, err := ProbeDeciderHealth(context.Background(), mustDecider("http://127.0.0.1:1")); err != nil || health.Reachable || health.Reason == "" {
		t.Fatalf("dead server not honest: %+v %v", health, err)
	}
}

func TestAskDecider(t *testing.T) {
	var served map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&served); err != nil {
			t.Errorf("request body was not JSON: %v", err)
		}
		resp := `{"model":"strands-decider-2B","answers":{` +
			`"urgent":{"type":"noul","noul":0.858},` +
			`"repo":{"type":"choice","choice":"Sample/app","probabilities":{"Sample/app":0.773,"tools/temper":0.227},"confidence":0.659},` +
			`"frustration":{"type":"score","score":1.03,"legend":{"0":"calm","1":"frustrated"},"probabilities":{"0":0.196,"1":0.574},"confidence":0.509}}` +
			`,"usage":{"input_tokens":12,"output_tokens":0}}`
		_, _ = w.Write([]byte(resp))
	}))
	defer server.Close()
	questions := []DeciderQuestion{
		{Name: "urgent", Noul: &DeciderNoul{Instructions: "Does this convey urgency?"}},
		{Name: "repo", Choice: &DeciderChoice{Instructions: "Which repo owns this?", Criteria: map[string]string{"Sample/app": "product code", "tools/temper": "tooling"}}},
		{Name: "frustration", Score: &DeciderScore{Instructions: "How frustrated?", Criteria: []string{"calm", "frustrated"}}},
	}
	resp, err := AskDecider(context.Background(), http.DefaultClient, mustDecider(server.URL), "payout failing 3 days", questions)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Model != "strands-decider-2B" || len(resp.Answers) != 3 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if got := *resp.Answers["repo"].Confidence; got != 0.659 {
		t.Fatalf("confidence lost: %v", got)
	}
	if len(resp.Answers["repo"].Probabilities) != 2 || len(resp.Answers["frustration"].Legend) != 2 {
		t.Fatalf("per-option probabilities not carried through: %+v", resp.Answers)
	}
	// The wire payload matches the System One schema exactly.
	qs, ok := served["questions"].(map[string]any)
	if !ok || len(qs) != 3 {
		t.Fatalf("questions payload malformed: %+v", served["questions"])
	}
	repo, _ := json.Marshal(qs["repo"])
	want := `{"criteria":{"Sample/app":"product code","tools/temper":"tooling"},"instructions":"Which repo owns this?","type":"choice"}`
	if string(repo) != want {
		t.Fatalf("choice wire shape unexpected:\n got %s\nwant %s", repo, want)
	}

	errorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer errorServer.Close()

	caseBody := func(t *testing.T, body string) string {
		t.Helper()
		caseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(caseServer.Close)
		return caseServer.URL
	}

	// Client-side rejections (never reach HTTP) plus server-side decode
	// failures, each with the message fragment the operator reads.
	malformed := []struct {
		name      string
		url       string
		questions []DeciderQuestion
		want      string
	}{
		{"missing-answer", caseBody(t, `{"model":"m","answers":{}}`), []DeciderQuestion{{Name: "urgent", Noul: &DeciderNoul{}}}, `missing an answer`},
		{"type-mismatch", caseBody(t, `{"model":"m","answers":{"urgent":{"type":"choice","choice":"x","confidence":1.0}}}`), []DeciderQuestion{{Name: "urgent", Noul: &DeciderNoul{}}}, `not a noul answer`},
		{"empty-choice-answer", caseBody(t, `{"model":"m","answers":{"repo":{"type":"choice","confidence":0.5}}}`), []DeciderQuestion{{Name: "repo", Choice: &DeciderChoice{Criteria: map[string]string{"a": "", "b": ""}}}}, `not a complete choice answer`},
		{"http-error", errorServer.URL, []DeciderQuestion{{Name: "a", Choice: &DeciderChoice{Criteria: map[string]string{"a": "", "b": ""}}}}, "decider server returned"},
		{"no-questions", server.URL, nil, "at least one question"},
		{"one-option", server.URL, []DeciderQuestion{{Name: "a", Choice: &DeciderChoice{Criteria: map[string]string{"solo": ""}}}}, `at least two options`},
		{"bad-score", server.URL, []DeciderQuestion{{Name: "a", Score: &DeciderScore{Criteria: []string{"only"}}}}, `two to ten levels`},
		{"unnamed", server.URL, []DeciderQuestion{{Name: "  ", Choice: &DeciderChoice{Criteria: map[string]string{"a": "", "b": ""}}}}, `unique non-empty names`},
		{"untyped", server.URL, []DeciderQuestion{{Name: "a"}}, `no typed question body`},
	}
	for _, c := range malformed {
		if _, err := AskDecider(context.Background(), http.DefaultClient, mustDecider(c.url), "state", c.questions); err == nil {
			t.Errorf("%s: request accepted", c.name)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error lacks %q: %v", c.name, c.want, err)
		}
	}
}
