// Package prsandbox confines unattended PR workers to job data and one Spark model.
package prsandbox

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

const chatPath = "/v1/chat/completions"

// Rebuild the request instead of forwarding arbitrary OpenAI-compatible server
// extensions (including model overrides, remote media and server-side tools).
func chatBody(r io.Reader, model string) ([]byte, bool) {
	d := json.NewDecoder(r)
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]any)
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if !ok || err != nil {
			return nil, false
		}
		if _, exists := fields[k]; exists {
			return nil, false
		}
		var value any
		if d.Decode(&value) != nil {
			return nil, false
		}
		switch k {
		case "model", "messages", "tools", "tool_choice", "stream", "stream_options", "temperature", "top_p", "max_tokens", "max_completion_tokens", "parallel_tool_calls", "stop", "reasoning_effort":
			fields[k] = value
		}
	}
	if _, err := d.Token(); err != nil || d.Decode(new(any)) != io.EOF || fields["model"] != model {
		return nil, false
	}
	messages, _ := fields["messages"].([]any)
	if len(messages) == 0 {
		return nil, false
	}
	for _, raw := range messages {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, false
		}
		for k := range m {
			switch k {
			case "role", "name", "content", "tool_calls", "tool_call_id", "reasoning_content", "reasoning":
			default:
				delete(m, k)
			}
		}
		switch content := m["content"].(type) {
		case nil, string:
		case []any:
			for _, v := range content {
				part, _ := v.(map[string]any)
				if len(part) != 2 || part["type"] != "text" {
					return nil, false
				}
				if _, ok := part["text"].(string); !ok {
					return nil, false
				}
			}
		default:
			return nil, false
		}
	}
	if tools, ok := fields["tools"]; ok {
		list, ok := tools.([]any)
		if !ok {
			return nil, false
		}
		for _, t := range list {
			tool, _ := t.(map[string]any)
			if tool["type"] != "function" {
				return nil, false
			}
		}
	}
	b, err := json.Marshal(fields)
	return b, err == nil
}

func broker(origin, model string, transport http.RoundTripper) http.Handler {
	client := &http.Client{Transport: transport, Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.RequestURI != chatPath {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, ok := chatBody(http.MaxBytesReader(w, r.Body, 8<<20), model)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, origin+chatPath, bytes.NewReader(body))
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		// Flush each chunk so OMP receives streaming tool calls promptly.
		reader := io.LimitReader(resp.Body, 32<<20)
		buf := make([]byte, 32<<10)
		for {
			n, err := reader.Read(buf)
			if n > 0 {
				if _, e := w.Write(buf[:n]); e != nil {
					return
				}
				_ = http.NewResponseController(w).Flush()
			}
			if err != nil {
				return
			}
		}
	})
}
