package vcto

import (
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func acceptanceReadyWorker(id, identity string) WorkerStatus {
	q := 100
	return WorkerStatus{
		ID: id, Identity: identity, Agent: "codex", Provider: "openai",
		Repos: []string{"demo/api"}, Roles: []string{"build", "acceptance"},
		Health: "ready", ObservedAt: time.Now().Add(-time.Second), ValidForSeconds: 600,
		Capacity: 1,
		Quotas:   []QuotaWindow{{RemainingPercent: &q, ResetsAt: time.Now().Add(time.Hour)}},
	}
}

func TestSelectWorkerAcceptsAcceptanceRole(t *testing.T) {
	cfg := config.Defaults()
	req := DispatchRequest{Repo: "demo/api", Role: "acceptance", Builder: "builder-identity"}
	workers := []WorkerStatus{acceptanceReadyWorker("acceptance-1", "acceptance-identity")}
	decision, err := SelectWorker(cfg, req, workers, time.Now())
	if err != nil {
		t.Fatalf("SelectWorker: %v", err)
	}
	if decision.State != "selected" || decision.Selected == nil || decision.Selected.Worker != "acceptance-1" {
		t.Fatalf("expected acceptance-1 to be selected, got %+v", decision)
	}
}

func TestSelectWorkerAcceptanceRequiresBuilder(t *testing.T) {
	cfg := config.Defaults()
	req := DispatchRequest{Repo: "demo/api", Role: "acceptance"}
	_, err := SelectWorker(cfg, req, nil, time.Now())
	if err == nil || !strings.Contains(err.Error(), "requires the builder identity") {
		t.Fatalf("expected builder-required error, got %v", err)
	}
}

func TestSelectWorkerAcceptanceRejectsBuilderAsRunner(t *testing.T) {
	cfg := config.Defaults()
	workers := []WorkerStatus{acceptanceReadyWorker("acceptance-1", "shared")}
	req := DispatchRequest{Repo: "demo/api", Role: "acceptance", Builder: "shared"}
	decision, err := SelectWorker(cfg, req, workers, time.Now())
	if err != nil {
		t.Fatalf("SelectWorker: %v", err)
	}
	if decision.State == "selected" {
		t.Fatalf("builder identity must not acceptance-run its own work")
	}
	var found bool
	for _, c := range decision.Checks {
		if strings.Contains(c.Reason, "builder cannot acceptance their own work") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected independence reason, got %+v", decision.Checks)
	}
}

func TestSelectWorkerRejectsUnknownRole(t *testing.T) {
	cfg := config.Defaults()
	req := DispatchRequest{Repo: "demo/api", Role: "deploy"}
	_, err := SelectWorker(cfg, req, nil, time.Now())
	if err == nil || !strings.Contains(err.Error(), "use role build, review, or acceptance") {
		t.Fatalf("expected role allowlist error, got %v", err)
	}
}
