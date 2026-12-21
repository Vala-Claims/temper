package vcto

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/config"
)

func TestDispatchPreviewOccupancyRefusesFullCapacity(t *testing.T) {
	root := t.TempDir()
	old := liveSessionPicks
	t.Cleanup(func() { liveSessionPicks = old })
	liveSessionPicks = func(context.Context, string) ([]agent.SessionPick, error) {
		return []agent.SessionPick{{Agent: "cursor", Workspace: root}}, nil
	}
	now := time.Now().UTC()
	fixture := bytes.NewBufferString(`{"request":{"repo":"demo/api","role":"build"},"workers":[{"id":"cursor","identity":"c","agent":"cursor","provider":"cursor","repos":["demo/api"],"roles":["build"],"health":"ready","observed_at":"` + now.Format(time.RFC3339Nano) + `","valid_for_seconds":300,"capacity":1,"active":0,"quotas":[{"remaining_percent":80,"resets_at":"` + now.Add(2*time.Hour).Format(time.RFC3339Nano) + `"}]}]}`)
	decision, err := ReadDispatchPreviewFullWithOccupancy(fixture, config.Config{}, now, nil, nil, nil, &OccupancyOpts{Checkout: root})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Selected != nil {
		t.Fatal("expected no selection when scoped session fills capacity")
	}
	found := false
	for _, c := range decision.Checks {
		if c.Worker == "cursor" && strings.Contains(c.Reason, "capacity") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected capacity refusal, checks=%+v", decision.Checks)
	}
}
