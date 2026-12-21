package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func deciderAnswerServer(t *testing.T, body string) (string, func()) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/systemone" && r.Method == http.MethodPost {
			_, _ = w.Write([]byte(body))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","checkpoint":"c","device":"mlx"}`))
	}))
	return server.URL, server.Close
}

const advisoryAnswer = `{"model":"m","answers":{` +
	`"repo":{"type":"choice","choice":"sample/app","probabilities":{"sample/app":0.773,"example/temper":0.227},"confidence":0.659},` +
	`"urgent":{"type":"noul","noul":0.858}},"usage":{"input_tokens":10,"output_tokens":0}}`

func TestTriageAdvisory(t *testing.T) {
	url, stop := deciderAnswerServer(t, advisoryAnswer)
	defer stop()
	d := mustDecider(url)

	adv, err := TriageAdvisory(context.Background(), http.DefaultClient, d, "Payouts failing", "Dashboard totals wrong", []string{"Sample/App", "Example/Temper"})
	if err != nil {
		t.Fatal(err)
	}
	if adv.SuggestedRepo != "sample/app" || adv.Confidence != 0.659 || len(adv.Probabilities) != 2 || *adv.Urgent != 0.858 {
		t.Fatalf("advisory decoded wrong: %+v", adv)
	}

	// A suggestion outside the declared candidate set is an error, never a
	// rendering — the advisory only names options the operator declared.
	if _, err := TriageAdvisory(context.Background(), http.DefaultClient, d, "Payouts failing", "totals wrong", []string{"demo/other", "demo/another"}); err == nil || !strings.Contains(err.Error(), "outside the declared candidate set") {
		t.Fatalf("undeclared suggestion accepted: %v", err)
	}

	// No (or fewer than two) candidates: urgency-only consultation.
	adv, err = TriageAdvisory(context.Background(), http.DefaultClient, d, "Payouts failing", "totals wrong", nil)
	if err != nil {
		t.Fatal(err)
	}
	if adv.SuggestedRepo != "" || adv.Confidence != 0 || adv.Probabilities != nil || *adv.Urgent != 0.858 {
		t.Fatalf("urgency-only advisory carried choice fields: %+v", adv)
	}

	bad := []struct {
		name, body, want string
	}{
		{"incomplete-choice", `{"model":"m","answers":{"repo":{"type":"choice","probabilities":{}},"urgent":{"type":"noul","noul":0.5}}}`, "not a complete choice answer"},
		{"missing-urgent", `{"model":"m","answers":{"repo":{"type":"choice","choice":"sample/app","confidence":0.5}}}`, `missing an answer`},
		{"malformed", `not json`, "not readable JSON"},
	}
	for _, c := range bad {
		badURL, stop := deciderAnswerServer(t, c.body)
		if _, err := TriageAdvisory(context.Background(), http.DefaultClient, mustDecider(badURL), "t", "d", []string{"a/b", "c/d"}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: wrong failure: %v", c.name, err)
		}
		stop()
	}

	if _, err := TriageAdvisory(context.Background(), http.DefaultClient, mustDecider(url), "  ", "   ", []string{"a/b", "c/d"}); err == nil || !strings.Contains(err.Error(), "title or description") {
		t.Fatalf("empty state accepted: %v", err)
	}
}

func TestNewTriageAdvisor(t *testing.T) {
	adv, err := NewTriageAdvisor(Decider{}, nil, []string{"Sample/APP", "sample/app", "example/temper"})
	if err != nil {
		t.Fatal(err)
	}
	if len(adv.RepoOptions) != 2 || adv.RepoOptions[0] != "example/temper" || adv.RepoOptions[1] != "sample/app" {
		t.Fatalf("candidates not canonicalized: %v", adv.RepoOptions)
	}
	if adv, err := NewTriageAdvisor(Decider{}, nil, nil); err != nil || len(adv.RepoOptions) != 0 {
		t.Fatalf("urgency-only advisor rejected: %v %v", adv, err)
	}
	if _, err := NewTriageAdvisor(Decider{}, nil, []string{"no-slash"}); err == nil || !strings.Contains(err.Error(), `invalid decider repository candidate "no-slash"`) {
		t.Fatalf("invalid candidate accepted: %v", err)
	}
}

// triageFixtureCaller answers the Linear reads with a titled issue and hands
// decider questions to the seam.
func triageFixtureCaller(t *testing.T, now time.Time) linearToolCaller {
	t.Helper()
	return toolCall(func(_ context.Context, p *mcp.CallToolParams) (*mcp.CallToolResult, error) {
		var body []byte
		switch p.Name {
		case "get_issue":
			body, _ = json.Marshal(map[string]any{
				"id": "VAL-42", "uuid": "u-42", "teamId": "team", "statusType": "triage",
				"title": "Payout totals wrong after reauth", "description": "## Acceptance criteria\n- Totals match ledger",
				"updatedAt": now, "relations": json.RawMessage(`{"blockedBy":[]}`),
			})
		case "list_issue_statuses":
			body = []byte(`[{"id":"todo","type":"unstarted","name":"Todo"}]`)
		case "list_cycles":
			body = []byte(`[{"id":"cycle","isCurrent":true,"startsAt":"2026-11-17T00:00:00Z","endsAt":"2026-11-24T00:00:00Z"}]`)
		default:
			t.Fatalf("unexpected tool %s", p.Name)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil
	})
}

func TestPreviewTriageWithDecider(t *testing.T) {
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	advisor := &TriageAdvisor{Decider: mustDecider("http://127.0.0.1:1")}

	// The advisory attaches even to a blocked issue (its purpose is helping
	// the operator route), and a decider failure renders it absent without
	// failing the preview.
	census := 0
	orig := triageAskAdvisory
	triageAskAdvisory = func(context.Context, *TriageAdvisor, string, string) (*TriageDeciderAdvisory, error) {
		census++
		return &TriageDeciderAdvisory{SuggestedRepo: "sample/app", Confidence: 0.659, Urgent: &[]float64{0.858}[0]}, nil
	}
	defer func() { triageAskAdvisory = orig }()
	p, err := previewTriage(context.Background(), triageFixtureCaller(t, now), "VAL-42", "team", "demo/api", "owner", now, advisor)
	if err != nil || len(p.Blockers) != 0 || p.Decider == nil || p.Decider.SuggestedRepo != "sample/app" || census != 1 {
		t.Fatalf("advisory absent or preview changed: %+v %v (calls=%d)", p, err, census)
	}
	raw, _ := json.Marshal(p)
	if !strings.Contains(string(raw), `"decider":{`) {
		t.Fatalf("decider block not rendered in JSON: %s", raw)
	}

	triageAskAdvisory = func(context.Context, *TriageAdvisor, string, string) (*TriageDeciderAdvisory, error) {
		return nil, fmt.Errorf("decider server did not answer")
	}
	p, err = previewTriage(context.Background(), triageFixtureCaller(t, now), "VAL-42", "team", "demo/api", "owner", now, advisor)
	if err != nil || len(p.Blockers) != 0 || p.Decider != nil {
		t.Fatalf("decider failure leaked into the preview: %+v %v", p, err)
	}
	raw, _ = json.Marshal(p)
	if strings.Contains(string(raw), "decider") {
		t.Fatalf("failed advisory rendered anyway: %s", raw)
	}

	triageAskAdvisory = orig
	p, err = previewTriage(context.Background(), triageFixtureCaller(t, now), "VAL-42", "team", "demo/api", "owner", now, nil)
	if err != nil || p.Decider != nil {
		t.Fatalf("nil advisor consulted the decider: %+v %v", p, err)
	}

	// The real default seam against a dead server: advisory stays absent and
	// the preview completes on time.
	p, err = previewTriage(context.Background(), triageFixtureCaller(t, now), "VAL-42", "team", "demo/api", "owner", now, advisor)
	if err != nil || p.Decider != nil {
		t.Fatalf("dead decider changed the preview: %+v %v", p, err)
	}
}
