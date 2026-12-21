package agent

import (
	"encoding/json"
	"strings"
)

// parseOMPExport maps OMP transcript (JSON or JSONL) into Temper ingests.
// Accepts:
//   - {\"messages\": [{\"role\":\"user\",\"content\":\"hi\"}, ...]}
//   - [{\"role\":\"user\",\"content\":\"hi\"}, ...]
//   - JSONL per-line messages
func parseOMPExport(out string, cur ompCursor) ([]Ingest, ompCursor) {
	out = strings.TrimSpace(out)
	if out == "" {
		return nil, cur
	}
	var root any
	if err := json.Unmarshal([]byte(out), &root); err == nil {
		if msgs := ompMessages(root); msgs != nil {
			return parseOMPMessages(msgs, cur)
		}
	}
	// JSONL fallback.
	lines := splitNonEmpty(out)
	if len(lines) == 0 {
		return nil, cur
	}
	start := cur.n
	if start > len(lines) {
		start = 0
	}
	var evs []Ingest
	for _, line := range lines[start:] {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		evs = append(evs, ompMessage(m)...)
	}
	cur.n = len(lines)
	return evs, cur
}

func ompMessages(root any) []any {
	switch v := root.(type) {
	case []any:
		return v
	case map[string]any:
		if msgs, ok := v["messages"].([]any); ok {
			return msgs
		}
		if data, ok := v["data"].(map[string]any); ok {
			if msgs, ok := data["messages"].([]any); ok {
				return msgs
			}
		}
		if _, hasRole := v["role"]; hasRole {
			return []any{v}
		}
	}
	return nil
}

func parseOMPMessages(msgs []any, cur ompCursor) ([]Ingest, ompCursor) {
	if cur.n > len(msgs) {
		cur.n = 0
	}
	var evs []Ingest
	for _, item := range msgs[cur.n:] {
		raw, ok := item.(map[string]any)
		if !ok {
			continue
		}
		evs = append(evs, ompMessage(raw)...)
	}
	cur.n = len(msgs)
	return evs, cur
}

func ompMessage(raw map[string]any) []Ingest {
	role := strings.ToLower(firstString(raw, "role", "type"))
	switch role {
	case "user", "human":
		text := ompText(raw)
		if text == "" {
			return nil
		}
		return []Ingest{{Type: "user.message", Data: map[string]any{"text": text}}}
	case "tool":
		name := firstString(raw, "tool", "name", "tool_name")
		if name == "" {
			name = "omp"
		}
		text := ompText(raw)
		data := map[string]any{"tool": name, "output": text}
		if err := firstString(raw, "error"); err != "" {
			data["error"] = err
		}
		return []Ingest{{Type: "tool.completed", Data: data}}
	case "assistant", "model", "agent", "ai":
		var out []Ingest
		if reason := ompReasoning(raw); reason != "" {
			out = append(out, Ingest{Type: "model.thinking", Data: map[string]any{"text": reason}})
		}
		// Tool calls in parts or tool_calls.
		for _, tc := range ompToolCalls(raw) {
			out = append(out, Ingest{Type: "tool.requested", Data: map[string]any{"tool": tc.name, "args": tc.args}})
		}
		for _, tr := range ompToolResults(raw) {
			out = append(out, tr)
		}
		if text := ompText(raw); text != "" {
			out = append(out, Ingest{Type: "model.completed", Data: map[string]any{"content": text}})
		}
		return out
	default:
		// Try generic parts-based extraction.
		if text := ompText(raw); text != "" || len(ompToolCalls(raw)) > 0 {
			return ompMessage(map[string]any{"role": "assistant", "content": raw["content"], "parts": raw["parts"], "tool_calls": raw["tool_calls"]})
		}
		return nil
	}
}

func ompText(raw map[string]any) string {
	if s := firstString(raw, "content", "text", "message"); s != "" {
		if _, hasParts := raw["parts"]; !hasParts {
			return s
		}
	}
	if parts, ok := raw["parts"].([]any); ok {
		var b strings.Builder
		for _, p := range parts {
			m, ok := p.(map[string]any)
			if !ok {
				continue
			}
			typ := strings.ToLower(firstString(m, "type"))
			if typ != "" && typ != "text" && typ != "content" {
				continue
			}
			if s := firstString(m, "text", "content"); s != "" {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(s)
			}
		}
		if t := strings.TrimSpace(b.String()); t != "" {
			return t
		}
	}
	if cs, ok := raw["content"].([]any); ok {
		var b strings.Builder
		for _, c := range cs {
			m, ok := c.(map[string]any)
			if !ok {
				continue
			}
			if s := firstString(m, "text", "content"); s != "" {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(s)
			}
		}
		if t := strings.TrimSpace(b.String()); t != "" {
			return t
		}
	}
	return ""
}

func ompReasoning(raw map[string]any) string {
	if s := firstString(raw, "reasoning", "thinking", "reasoning_content"); s != "" {
		return s
	}
	if parts, ok := raw["parts"].([]any); ok {
		var b strings.Builder
		for _, p := range parts {
			m, ok := p.(map[string]any)
			if !ok {
				continue
			}
			typ := strings.ToLower(firstString(m, "type"))
			if typ != "thinking" && typ != "reasoning" && typ != "reasoning_content" {
				continue
			}
			if s := firstString(m, "text", "content", "thinking"); s != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(s)
			}
		}
		if b.Len() > 0 {
			return strings.TrimSpace(b.String())
		}
	}
	return ""
}

func ompToolCalls(raw map[string]any) []toolCall {
	var out []toolCall
	if tcs, ok := raw["tool_calls"].([]any); ok {
		for _, item := range tcs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name := firstString(m, "name", "tool", "function")
			args := firstString(m, "args", "arguments", "input")
			if args == "" {
				if v, ok := m["arguments"]; ok {
					args = stringifyJSON(v)
				}
			}
			if name != "" {
				out = append(out, toolCall{name: name, args: args})
			}
		}
	}
	if parts, ok := raw["parts"].([]any); ok {
		for _, p := range parts {
			m, ok := p.(map[string]any)
			if !ok {
				continue
			}
			typ := strings.ToLower(firstString(m, "type"))
			if typ != "tool" && typ != "tool_call" && typ != "tool-call" {
				continue
			}
			name := firstString(m, "tool", "name", "toolName")
			if name == "" {
				continue
			}
			args := firstString(m, "args", "arguments", "input")
			if args == "" {
				if v, ok := m["input"]; ok {
					args = stringifyJSON(v)
				}
			}
			out = append(out, toolCall{name: name, args: args})
		}
	}
	return out
}

func ompToolResults(raw map[string]any) []Ingest {
	parts, ok := raw["parts"].([]any)
	if !ok {
		return nil
	}
	var out []Ingest
	for _, p := range parts {
		m, ok := p.(map[string]any)
		if !ok {
			continue
		}
		typ := strings.ToLower(firstString(m, "type"))
		if typ != "tool_result" && typ != "tool-result" && typ != "tool_response" {
			continue
		}
		name := firstString(m, "tool", "name")
		if name == "" {
			name = "omp"
		}
		output := firstString(m, "output", "text", "content", "result")
		if output == "" {
			output = stringifyJSON(m["output"])
		}
		data := map[string]any{"tool": name, "output": output}
		if err := firstString(m, "error"); err != "" {
			data["error"] = err
		}
		out = append(out, Ingest{Type: "tool.completed", Data: data})
	}
	return out
}

func parseOMPSessionIDs(out string) []string {
	out = strings.TrimSpace(out)
	if out == "" {
		return nil
	}
	var root any
	if err := json.Unmarshal([]byte(out), &root); err != nil {
		return parseOMPSessionIDsTable(out)
	}
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	switch v := root.(type) {
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if s := firstString(m, "id", "sessionID", "session_id"); s != "" {
					add(s)
				}
			} else if s, ok := item.(string); ok {
				add(s)
			}
		}
	case map[string]any:
		if arr, ok := v["sessions"].([]any); ok {
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					if s := firstString(m, "id"); s != "" {
						add(s)
					}
				}
			}
		} else if s := firstString(v, "id"); s != "" {
			add(s)
		}
	}
	return ids
}

func parseOMPSessionIDsTable(out string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		for _, f := range strings.Fields(line) {
			if strings.HasPrefix(f, "ses_") || strings.HasPrefix(f, "omp_") || strings.HasPrefix(f, "session_") {
				if !seen[f] {
					seen[f] = true
					ids = append(ids, f)
				}
			}
		}
	}
	return ids
}

func pickOMPUnseen(ids []string, seen map[string]bool) (string, bool) {
	for _, id := range ids {
		if !seen[id] {
			return id, true
		}
	}
	return "", false
}
