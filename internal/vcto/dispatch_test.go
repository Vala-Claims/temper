package vcto

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func TestDispatchFixtureRoutesAroundWeeklyQuota(t *testing.T) {
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	cfg := config.Defaults()
	for _, tc := range []struct {
		name   string
		policy []config.Policy
		want   string
	}{
		{name: "weekly quota fallback", want: "codex"},
		{name: "policy fallback", policy: []config.Policy{{DenyAgents: []string{"codex"}}}, want: "ollama"},
		{name: "no silent fallback", policy: []config.Policy{{DenyAgents: []string{"codex", "native"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Open("testdata/dispatch.json")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			cfg.Arbiter.Policies = tc.policy
			d, err := ReadDispatchPreview(f, cfg, now)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if d.State != "queued" || d.Selected != nil {
					t.Fatalf("expected queue: %+v", d)
				}
			} else if d.State != "selected" || d.Selected == nil || d.Selected.Worker != tc.want {
				t.Fatalf("unexpected choice: %+v", d)
			}
			if !strings.Contains(d.Checks[2].Reason, "quota exhausted until 2026-11-22") {
				t.Fatalf("missing reset explanation: %+v", d.Checks)
			}
		})
	}
}

func TestDispatchReviewerExcludesBuilderAndStaleQuota(t *testing.T) {
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	q := 90
	w := WorkerStatus{ID: "one", Identity: "shared", Agent: "codex", Provider: "openai", Repos: []string{"demo/api"}, Roles: []string{"review"}, Health: "ready", ObservedAt: now, ValidForSeconds: 60, Capacity: 1, Quotas: []QuotaWindow{{RemainingPercent: &q, ResetsAt: now.Add(time.Minute)}}}
	another := w
	another.ID = "two"
	another.Identity = "independent"
	another.Quotas = []QuotaWindow{{RemainingPercent: &q, ResetsAt: now}}
	req := DispatchRequest{Repo: "demo/api", Role: "review", Builder: "Shared"}
	d, err := SelectWorker(config.Defaults(), req, []WorkerStatus{w, another}, now)
	if err != nil || d.Selected != nil || d.Checks[0].Reason != "builder cannot review their own work" || d.Checks[1].Reason != "quota is unknown or needs refresh" {
		t.Fatalf("unexpected review decision: %+v %v", d, err)
	}
	another.Quotas = w.Quotas
	d, err = SelectWorker(config.Defaults(), req, []WorkerStatus{w, another}, now)
	if err != nil || d.Selected == nil || d.Selected.Worker != "two" {
		t.Fatalf("unexpected review selection: %+v %v", d, err)
	}
}
