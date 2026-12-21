package vcto

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
)

func TestSessionUnderCheckout(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "pkg")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if !sessionUnderCheckout(root, root) {
		t.Fatal("same path should scope")
	}
	if !sessionUnderCheckout(child, root) {
		t.Fatal("child should scope")
	}
	if sessionUnderCheckout("", root) {
		t.Fatal("empty workspace must not scope")
	}
	if sessionUnderCheckout(t.TempDir(), root) {
		t.Fatal("unrelated path must not scope")
	}
}

func TestApplyOccupancyRaisesActive(t *testing.T) {
	root := t.TempDir()
	sessions := []ExternalSession{
		{Agent: "cursor", Workspace: root, Scoped: true},
		{Agent: "cursor", Workspace: root, Scoped: true},
	}
	workers := []WorkerStatus{{
		ID: "cursor", Agent: "cursor", Provider: "cursor", Repos: []string{"demo/api"},
		Roles: []string{"build"}, Health: "ready", Capacity: 2, Active: 0,
		ObservedAt: time.Now(), ValidForSeconds: 300,
		Quotas: []QuotaWindow{{RemainingPercent: ptrInt(50), ResetsAt: time.Now().Add(time.Hour)}},
	}}
	merged := ApplyOccupancy(workers, "demo/api", root, sessions)
	if merged[0].Active != 2 {
		t.Fatalf("expected active 2, got %d", merged[0].Active)
	}
}

func TestApplyOccupancySkipsUnscopedHermes(t *testing.T) {
	root := t.TempDir()
	sessions := []ExternalSession{
		{Agent: "hermes", Workspace: "", Scoped: false},
	}
	workers := []WorkerStatus{{
		ID: "hermes", Agent: "hermes", Provider: "ollama-cloud", Repos: []string{"demo/api"},
		Roles: []string{"build"}, Health: "ready", Capacity: 1, Active: 0,
		ObservedAt: time.Now(), ValidForSeconds: 300,
		Quotas: []QuotaWindow{{RemainingPercent: ptrInt(50), ResetsAt: time.Now().Add(time.Hour)}},
	}}
	merged := ApplyOccupancy(workers, "demo/api", root, sessions)
	if merged[0].Active != 0 {
		t.Fatalf("unscoped session must not raise active, got %d", merged[0].Active)
	}
}

func TestProbeExternalSessionsMocked(t *testing.T) {
	root := t.TempDir()
	old := liveSessionPicks
	t.Cleanup(func() { liveSessionPicks = old })
	liveSessionPicks = func(context.Context, string) ([]agent.SessionPick, error) {
		return []agent.SessionPick{
			{Agent: "cursor", SessionID: "a", Workspace: root, Label: "one"},
			{Agent: "hermes", SessionID: "b", Workspace: "", Label: "global"},
		}, nil
	}
	sessions, err := ProbeExternalSessions(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(sessions))
	}
	var scoped, unscoped int
	for _, s := range sessions {
		if s.Scoped {
			scoped++
		} else {
			unscoped++
		}
	}
	if scoped != 1 || unscoped != 1 {
		t.Fatalf("scoped=%d unscoped=%d", scoped, unscoped)
	}
}

func ptrInt(v int) *int { return &v }
