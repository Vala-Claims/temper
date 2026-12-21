package vcto

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func deciderWorkers(now time.Time) []WorkerStatus {
	ready := func(id, agentName, provider string) WorkerStatus {
		return WorkerStatus{
			ID: id, Identity: id, Agent: agentName, Provider: provider,
			Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
			ObservedAt: now, ValidForSeconds: 300, Capacity: 1,
			Quotas: []QuotaWindow{{RemainingPercent: &[]int{50}[0], ResetsAt: now.Add(2 * time.Hour)}},
		}
	}
	gated := ready("gated-worker", "codex", "openai")
	gated.Health = "down"
	return []WorkerStatus{
		ready("claude-worker", "claude-code", "anthropic"),
		ready("codex-worker", "codex", "openai"),
		ready("cursor-worker", "cursor", "cursor"),
		gated,
	}
}

func deciderFixtureWorkers(now time.Time, workers []WorkerStatus) *bytes.Buffer {
	input := dispatchInput{Request: DispatchRequest{Repo: "demo/api", Role: "build"}, Workers: workers}
	fixture, _ := json.Marshal(input)
	return bytes.NewBuffer(fixture)
}

func TestDispatchDeciderSuggestion(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	cfg := config.Defaults()

	// The fixture captures the scored option set so the test can prove a
	// gate-refused worker never reached the decider.
	var asked map[string]any
	var answers string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			_, _ = w.Write([]byte(`{"status":"ok","checkpoint":"c","device":"mlx"}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&asked); err != nil {
			t.Errorf("request body was not JSON: %v", err)
		}
		_, _ = w.Write([]byte(answers))
	}))
	defer server.Close()
	answers = `{"model":"m","answers":{"harness":{"type":"choice","choice":"claude-worker:claude-sonnet-5","probabilities":{"claude-worker:claude-sonnet-5":0.61,"codex-worker:gpt-5.3-codex":0.39},"confidence":0.22}},"usage":{"input_tokens":5,"output_tokens":0}}`

	advisor, err := NewDispatchAdvisor(mustDecider(server.URL), http.DefaultClient, map[string]string{
		"claude-worker": "claude-sonnet-5",
		"codex-worker":  "gpt-5.3-codex",
		"gated-worker":  "o3",
	}, "Ship the payout reconciliation fix", false)
	if err != nil {
		t.Fatal(err)
	}

	decision, err := ReadDispatchPreviewWithAdvisor(deciderFixtureWorkers(now, deciderWorkers(now)), cfg, now, advisor)
	if err != nil {
		t.Fatal(err)
	}
	if decision.Decider == nil || decision.Decider.SuggestedWorker != "claude-worker" || decision.Decider.WorkerModel != "claude-sonnet-5" || decision.Decider.Agent != "claude-code" || decision.Decider.Provider != "anthropic" {
		t.Fatalf("harness suggestion wrong: %+v", decision.Decider)
	}
	if decision.Decider.Confidence != 0.22 || len(decision.Decider.Probabilities) != 2 {
		t.Fatalf("advisory confidence or probabilities wrong: %+v", decision.Decider)
	}
	if decision.Selected == nil || decision.Selected.Worker != "claude-worker" {
		// Selection stays policy-driven (sorted-ID tie-break on equal load
		// and quota) — never decider-driven.
		t.Fatalf("selection wrong: %+v", decision.Selected)
	}
	qs := asked["questions"].(map[string]any)
	if _, ok := qs["harness"]; !ok {
		t.Fatalf("harness question missing: %+v", qs)
	}
	if asked["state"] != "Ship the payout reconciliation fix" {
		t.Fatalf("advisory state is not the declared job context: %+v", asked["state"])
	}
	criteria := qs["harness"].(map[string]any)["criteria"].(map[string]any)
	if len(criteria) != 2 {
		t.Fatalf("expected 2 eligible options, got %v", criteria)
	}
	_, refusedScored := criteria["gated-worker:o3"]
	_, cursorScored := criteria["cursor-worker:composer-2.5"]
	if refusedScored {
		t.Fatalf("gate-refused worker reached the decider: %v", criteria)
	}
	if cursorScored {
		t.Fatalf("undeclared cursor model reached the decider: %v", criteria)
	}

	// The selection and checks are bit-identical to the nil-advisor run.
	plain, err := ReadDispatchPreview(deciderFixtureWorkers(now, deciderWorkers(now)), cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain.Checks, decision.Checks) || plain.State != decision.State || !reflect.DeepEqual(plain.Selected, decision.Selected) {
		t.Fatalf("advisory changed the decision: %+v vs %+v", plain, decision)
	}
	rawPlain, _ := json.Marshal(plain)
	if strings.Contains(string(rawPlain), "decider") {
		t.Fatalf("nil advisor rendered a decider block: %s", rawPlain)
	}

	// A decider that names a worker outside the declared candidate set
	// renders nothing — the suggestion only ever names declared options.
	answers = `{"model":"m","answers":{"harness":{"type":"choice","choice":"someone-else:x","probabilities":{},"confidence":0.9}}}`
	decision, err = ReadDispatchPreviewWithAdvisor(deciderFixtureWorkers(now, deciderWorkers(now)), cfg, now, advisor)
	if err != nil || decision.Decider != nil {
		t.Fatalf("undeclared suggestion rendered: %+v %v", decision.Decider, err)
	}

	// Dead server: block absent, preview unchanged.
	dead, err := NewDispatchAdvisor(mustDecider("http://127.0.0.1:1"), http.DefaultClient, map[string]string{"claude-worker": "claude-sonnet-5", "codex-worker": "gpt-5.3-codex"}, "Fix payouts", false)
	if err != nil {
		t.Fatal(err)
	}
	decision, err = ReadDispatchPreviewWithAdvisor(deciderFixtureWorkers(now, deciderWorkers(now)), cfg, now, dead)
	if err != nil || decision.Decider != nil {
		t.Fatalf("dead decider changed the preview: %+v %v", decision.Decider, err)
	}
}

func TestDispatchDeciderCursorMeterFilter(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	cfg := config.Defaults()
	var asked map[string]any
	answers := `{"model":"m","answers":{"harness":{"type":"choice","choice":"cursor-worker:claude-sonnet-5","probabilities":{"cursor-worker:claude-sonnet-5":0.9,"claude-worker:claude-sonnet-5":0.1},"confidence":0.8}}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&asked)
		_, _ = w.Write([]byte(answers))
	}))
	defer server.Close()

	// Cursor workers are candidates only on plan-quota models unless the
	// operator confirmed the add-on meter: claude-* on cursor drops out of
	// the option set, leaving one viable option and no block.
	advisor, err := NewDispatchAdvisor(mustDecider(server.URL), http.DefaultClient, map[string]string{
		"claude-worker": "claude-sonnet-5",
		"cursor-worker": "claude-sonnet-5",
	}, "Fix payouts", false)
	if err != nil {
		t.Fatal(err)
	}
	decision, err := ReadDispatchPreviewWithAdvisor(deciderFixtureWorkers(now, deciderWorkers(now)), cfg, now, advisor)
	if err != nil || decision.Decider != nil {
		t.Fatalf("unconfirmed add-on model was suggested: %+v %v", decision.Decider, err)
	}

	advisor, err = NewDispatchAdvisor(mustDecider(server.URL), http.DefaultClient, map[string]string{
		"claude-worker": "claude-sonnet-5",
		"cursor-worker": "claude-sonnet-5",
	}, "Fix payouts", true)
	if err != nil {
		t.Fatal(err)
	}
	decision, err = ReadDispatchPreviewWithAdvisor(deciderFixtureWorkers(now, deciderWorkers(now)), cfg, now, advisor)
	if err != nil || decision.Decider == nil || decision.Decider.SuggestedWorker != "cursor-worker" {
		t.Fatalf("confirmed add-on model excluded: %+v %v", decision.Decider, err)
	}

	// Plan-quota cursor models need no confirmation.
	asked = nil
	answers = `{"model":"m","answers":{"harness":{"type":"choice","choice":"cursor-worker:composer-2.5","probabilities":{"cursor-worker:composer-2.5":0.7,"claude-worker:claude-sonnet-5":0.3},"confidence":0.4}}}`
	advisor, err = NewDispatchAdvisor(mustDecider(server.URL), http.DefaultClient, map[string]string{
		"claude-worker": "claude-sonnet-5",
		"cursor-worker": "composer-2.5",
	}, "Fix payouts", false)
	if err != nil {
		t.Fatal(err)
	}
	decision, err = ReadDispatchPreviewWithAdvisor(deciderFixtureWorkers(now, deciderWorkers(now)), cfg, now, advisor)
	if err != nil || decision.Decider == nil || decision.Decider.WorkerModel != "composer-2.5" {
		t.Fatalf("plan-quota cursor model excluded: %+v %v", decision.Decider, err)
	}
	if asked == nil {
		t.Fatal("decider was never asked")
	}
}

func TestNewDispatchAdvisor(t *testing.T) {
	if _, err := NewDispatchAdvisor(Decider{}, nil, nil, "", false); err == nil || !strings.Contains(err.Error(), "--goal") {
		t.Fatalf("empty job context accepted: %v", err)
	}
	if _, err := NewDispatchAdvisor(Decider{}, nil, map[string]string{"bad id!": "m"}, "goal", false); err == nil || !strings.Contains(err.Error(), `invalid harness candidate worker "bad id!"`) {
		t.Fatalf("invalid worker accepted: %v", err)
	}
	if _, err := NewDispatchAdvisor(Decider{}, nil, map[string]string{"w": "  "}, "goal", false); err == nil || !strings.Contains(err.Error(), `needs a model`) {
		t.Fatalf("empty model accepted: %v", err)
	}
	advisor, err := NewDispatchAdvisor(Decider{}, nil, map[string]string{"cursor": "composer-2.5", "codex": "gpt-5.3-codex"}, " goal ", true)
	if err != nil || advisor.Goal != "goal" || advisor.WorkerModels["cursor"] != "composer-2.5" || !advisor.CursorAddOnOK {
		t.Fatalf("advisor not built: %+v %v", advisor, err)
	}
}
