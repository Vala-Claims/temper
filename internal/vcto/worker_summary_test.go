package vcto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func intPtr(v int) *int { return &v }

func TestSummarizeWorkersPicksTightestQuota(t *testing.T) {
	now := time.Now()
	observed := now.Add(-30 * time.Second)
	reset := now.Add(30 * time.Minute)
	workers := []WorkerStatus{{
		ID: "codex-1", Identity: "builder-a", Agent: "codex", Provider: "openai",
		Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
		ObservedAt: observed, ValidForSeconds: 120, Capacity: 2, Active: 1,
		Quotas: []QuotaWindow{{RemainingPercent: intPtr(80), ResetsAt: reset}, {RemainingPercent: intPtr(12), ResetsAt: reset}, {RemainingPercent: nil, ResetsAt: reset}},
	}}
	got := SummarizeWorkers(workers, now)
	if len(got) != 1 {
		t.Fatalf("got %d summaries", len(got))
	}
	s := got[0]
	if s.RemainingPercent == nil || *s.RemainingPercent != 12 {
		t.Fatalf("expected tightest quota 12, got %+v", s.RemainingPercent)
	}
	if !s.Fresh {
		t.Fatalf("worker within observation window should be fresh")
	}
	if !s.ResetsAt.Equal(reset.UTC()) {
		t.Fatalf("unexpected resets_at: %v", s.ResetsAt)
	}
}

func TestSummarizeWorkersFreshnessAndPause(t *testing.T) {
	now := time.Now()
	workers := []WorkerStatus{{
		ID: "stale-1", Identity: "builder-a", Agent: "codex", Provider: "openai",
		Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
		ObservedAt: now.Add(-10 * time.Minute), ValidForSeconds: 60, // expired
		Capacity: 1,
	}, {
		ID: "paused-1", Identity: "builder-b", Agent: "cursor", Provider: "cursor",
		Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
		ObservedAt: now.Add(-30 * time.Second), ValidForSeconds: 120,
		Capacity: 1, PauseUntil: now.Add(time.Hour),
	}}
	got := SummarizeWorkers(workers, now)
	if len(got) != 2 {
		t.Fatalf("expected 2 summaries, got %d", len(got))
	}
	byID := map[string]WorkerSummary{}
	for _, w := range got {
		byID[w.ID] = w
	}
	if byID["stale-1"].Fresh {
		t.Fatalf("stale worker should not be fresh")
	}
	if !byID["paused-1"].Fresh {
		t.Fatalf("recently-observed paused worker is still fresh")
	}
	if byID["paused-1"].PausedUntil.IsZero() {
		t.Fatalf("paused worker should have paused_until set")
	}
}

func TestSummarizeWorkersIsDeterministic(t *testing.T) {
	now := time.Now()
	workers := []WorkerStatus{
		{ID: "zeta", Identity: "a", Agent: "codex", Provider: "openai", Repos: []string{"z/one", "a/one"}, Roles: []string{"review", "build"}, Health: "ready", ObservedAt: now, ValidForSeconds: 60, Capacity: 1},
		{ID: "alpha", Identity: "b", Agent: "codex", Provider: "openai", Repos: []string{"a/one"}, Roles: []string{"build"}, Health: "ready", ObservedAt: now, ValidForSeconds: 60, Capacity: 1},
	}
	got := SummarizeWorkers(workers, now)
	if got[0].ID != "alpha" || got[1].ID != "zeta" {
		t.Fatalf("expected sorted by ID, got %+v", got)
	}
	if got[0].Repos[0] != "a/one" {
		t.Fatalf("repos should be sorted: %+v", got[0].Repos)
	}
	if got[1].Roles[0] != "build" || got[1].Roles[1] != "review" {
		t.Fatalf("roles should be sorted: %+v", got[1].Roles)
	}
}

func TestReadWorkerInventoryHappyPath(t *testing.T) {
	raw := `{"workers":[{"id":"codex-1","identity":"b","agent":"codex","provider":"openai","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"2026-11-20T23:00:00Z","valid_for_seconds":60,"capacity":1}]}`
	got, err := ReadWorkerInventory(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadWorkerInventory: %v", err)
	}
	if len(got) != 1 || got[0].ID != "codex-1" {
		t.Fatalf("unexpected workers: %+v", got)
	}
}

func TestReadWorkerInventoryRejectsDuplicatesAndBadFields(t *testing.T) {
	cases := map[string]string{
		"duplicate":     `{"workers":[{"id":"x","identity":"b","agent":"codex","provider":"openai","repos":["r"],"roles":["build"],"health":"ready","observed_at":"2026-11-20T23:00:00Z","valid_for_seconds":60,"capacity":1},{"id":"x","identity":"b","agent":"codex","provider":"openai","repos":["r"],"roles":["build"],"health":"ready","observed_at":"2026-11-20T23:00:00Z","valid_for_seconds":60,"capacity":1}]}`,
		"unknown field": `{"workers":[],"typo":true}`,
		"invalid id":    `{"workers":[{"id":"bad id","identity":"b","agent":"codex","provider":"openai","repos":["r"],"roles":["build"],"health":"ready","observed_at":"2026-11-20T23:00:00Z","valid_for_seconds":60,"capacity":1}]}`,
		"missing array": `{}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadWorkerInventory(strings.NewReader(body)); err == nil {
				t.Fatalf("expected error for %q", name)
			}
		})
	}
}

func TestWorkerSummaryJSONShape(t *testing.T) {
	now := time.Now()
	worker := WorkerStatus{ID: "codex-1", Identity: "b", Agent: "codex", Provider: "openai", Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready", ObservedAt: now.Add(-30 * time.Second), ValidForSeconds: 120, Capacity: 1, Quotas: []QuotaWindow{{RemainingPercent: intPtr(50), ResetsAt: now.Add(time.Hour)}}}
	raw, err := json.Marshal(SummarizeWorkers([]WorkerStatus{worker}, now)[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"id":"codex-1"`, `"remaining_percent":50`, `"fresh":true`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %q in %s", want, raw)
		}
	}
}
