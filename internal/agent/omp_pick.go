package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func LiveOMPPicks(ctx context.Context) ([]SessionPick, error) { return liveOMPPicks(ctx) }

func liveOMPPicks(ctx context.Context) ([]SessionPick, error) {
	// Try CLI session list first.
	if out, err := defaultExec(ctx, "omp", []string{"session", "list", "--format", "json", "--limit", "20"}); err == nil {
		if picks := parseOMPSessionPicks(out); len(picks) > 0 {
			return picks, nil
		}
	}
	// Fallback to session file discovery.
	root := ompSessionsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil
	}
	var picks []SessionPick
	for _, e := range entries {
		id := e.Name()
		if strings.HasSuffix(id, ".jsonl") || strings.HasSuffix(id, ".json") {
			id = strings.TrimSuffix(strings.TrimSuffix(id, ".jsonl"), ".json")
		}
		if id == "" {
			continue
		}
		p := SessionPick{Agent: "omp", SessionID: id, Label: shortSessionLabel(id), Preview: "omp"}
		// Try to get mod time from file.
		candidates := []string{
			filepath.Join(root, e.Name()),
			filepath.Join(root, id, "session.jsonl"),
		}
		for _, c := range candidates {
			if fi, err := os.Stat(c); err == nil {
				p.ModTime = fi.ModTime()
				break
			}
		}
		picks = append(picks, p)
	}
	return picks, nil
}

func parseOMPSessionPicks(out string) []SessionPick {
	out = strings.TrimSpace(out)
	if out == "" {
		return nil
	}
	var root any
	if err := json.Unmarshal([]byte(out), &root); err != nil {
		var picks []SessionPick
		for _, id := range parseOMPSessionIDsTable(out) {
			picks = append(picks, SessionPick{Agent: "omp", SessionID: id, Label: shortSessionLabel(id)})
		}
		return picks
	}
	var rows []any
	switch v := root.(type) {
	case []any:
		rows = v
	case map[string]any:
		if arr, ok := v["sessions"].([]any); ok {
			rows = arr
		} else {
			rows = []any{v}
		}
	}
	var picks []SessionPick
	seen := map[string]bool{}
	for _, item := range rows {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := firstString(m, "id", "sessionID", "session_id")
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		label := firstString(m, "title", "name", "label")
		if label == "" {
			label = shortSessionLabel(id)
		}
		ws := firstString(m, "directory", "workspace", "path")
		var mod time.Time
		if n, ok := asFloat(m["updated"]); ok && n > 0 {
			mod = unixMaybeMs(n)
		}
		picks = append(picks, SessionPick{Agent: "omp", SessionID: id, Workspace: ws, Label: label, Preview: "omp", ModTime: mod})
	}
	return picks
}
