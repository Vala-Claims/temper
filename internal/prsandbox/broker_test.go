package prsandbox

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBroker(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != chatPath || r.Header.Get("Authorization") != "" || r.Header.Get("X-Host") != "" {
			t.Error("untrusted request forwarded")
		}
		if calls.Load() > 1 {
			http.Redirect(w, r, "/elsewhere", 307)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Set-Cookie", "private")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer up.Close()
	h := broker(up.URL, "approved", up.Client().Transport)
	const good = `{"model":"approved","messages":[{"role":"user","content":[{"type":"text","text":"ok"}]}],"stream":true}`
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", chatPath, good, 400},
		{"POST", chatPath + "?x", good, 400},
		{"POST", "/v1/models", good, 400},
		{"POST", chatPath, strings.Replace(good, "approved", "other", 1), 400},
		{"POST", chatPath, strings.Replace(good, `"model":`, `"model":"other","model":`, 1), 400},
		{"POST", chatPath, strings.Replace(good, `"type":"text"`, `"type":"image_url"`, 1), 400},
		{"POST", chatPath, good + good, 400},
		{"POST", chatPath, good, 200},
		{"POST", chatPath, good, 502},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer fixture")
		r.Header.Set("X-Host", "fixture")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Set-Cookie") != "" || (tc.status == 200 && w.Body.String() != "data: [DONE]\n\n") {
			t.Fatalf("%s %s: got %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("unexpected calls: %d", calls.Load())
	}
}

func TestOMPSparkModelLimits(t *testing.T) {
	b, err := modelsYAML("http://127.0.0.1:1234/v1", "qwen4-35b-a3b")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Providers map[string]struct {
			BaseURL string `json:"baseUrl"`
			Models  []struct {
				ID            string `json:"id"`
				ContextWindow int    `json:"contextWindow"`
				MaxTokens     int    `json:"maxTokens"`
			} `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	spark, ok := cfg.Providers["spark"]
	if !ok || spark.BaseURL != "http://127.0.0.1:1234/v1" || len(spark.Models) != 1 {
		t.Fatalf("unexpected provider: %s", b)
	}
	m := spark.Models[0]
	if m.ID != "qwen4-35b-a3b" || m.ContextWindow != modelContextWindow || m.MaxTokens != maxModelReplyTokens {
		t.Fatalf("unbounded model config: %+v", m)
	}
}

func TestWorkerTools(t *testing.T) {
	for _, action := range []string{"review", "incremental", "classify", "investigate"} {
		if got := workerTools(action); got != "write" {
			t.Fatalf("%s tools = %q", action, got)
		}
	}
	if got := workerTools("remediate"); got != "read,edit,write,grep,glob" {
		t.Fatalf("remediate tools = %q", got)
	}
}

func TestOMPArgsBoundAndAutoApprove(t *testing.T) {
	args := ompArgs("remediate", "demo-model", "PROMPT")
	if args[len(args)-1] != "PROMPT" {
		t.Fatalf("prompt must be last: %v", args)
	}
	has := map[string]bool{}
	for i, a := range args {
		if a == "--auto-approve" {
			has[a] = true
		}
		if a == "--max-time" && i+1 < len(args) && args[i+1] == workerMaxTime {
			has["--max-time"] = true
		}
	}
	if !has["--auto-approve"] || !has["--max-time"] {
		t.Fatalf("missing worker bounds/flags: %v", args)
	}
}
