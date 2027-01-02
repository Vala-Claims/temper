package vcto

import (
	"strings"
	"testing"
	"time"
)

func TestApplyRemoteOccupancySharedHostCapacity(t *testing.T) {
	sessions := []ExternalSession{
		{Agent: "omp", Host: "pi", State: "working"},
		{Agent: "pi", Host: "pi", State: "blocked"},
		{Agent: "codex", Host: "pi", State: "done"},
		{Agent: "omp", Host: "other", State: "working"},
	}
	workers := []WorkerStatus{
		{ID: "pi-omp", Agent: "omp", SSHHost: "pi", Capacity: 2, Active: 0},
		{ID: "pi-codex", Agent: "codex", SSHHost: "pi", Capacity: 2, Active: 0},
		{ID: "other-omp", Agent: "omp", SSHHost: "other", Capacity: 2, Active: 0},
		{ID: "local", Agent: "omp", Capacity: 2, Active: 0},
	}
	out := ApplyRemoteOccupancy(workers, "pi", sessions)
	if out[0].Active != 2 || out[1].Active != 2 {
		t.Fatalf("host occupancy must hit every pi row: %+v", out)
	}
	if out[2].Active != 0 || out[3].Active != 0 {
		t.Fatalf("other host and local rows untouched: %+v", out)
	}
}

func TestApplyOccupancyClaudeAliasMatchesClaudeCodeWorker(t *testing.T) {
	root := t.TempDir()
	sessions := []ExternalSession{{Agent: "claude", Workspace: root, Scoped: true}}
	workers := []WorkerStatus{{
		ID: "claude", Agent: "claude-code", Provider: "anthropic", Repos: []string{"demo/api"},
		Roles: []string{"build"}, Health: "ready", Capacity: 1, Active: 0,
		ObservedAt: time.Now(), ValidForSeconds: 300,
		Quotas: []QuotaWindow{{RemainingPercent: ptrInt(50), ResetsAt: time.Now().Add(time.Hour)}},
	}}
	if got := ApplyOccupancy(workers, "demo/api", root, sessions); got[0].Active != 1 {
		t.Fatalf("orca claude must occupy claude-code worker: %+v", got)
	}
}

func TestOrcaResolveCLIArgvInsideBranches(t *testing.T) {
	for _, branch := range []string{"then orca agent list --json", "then node", "then node \"$js\" agent list --json"} {
		if !strings.Contains(OrcaResolveCLI, branch) {
			t.Fatalf("argv missing from branch %q in %q", branch, OrcaResolveCLI)
		}
	}
	if strings.Contains(OrcaResolveCLI, "fi") && strings.HasSuffix(strings.TrimSpace(OrcaResolveCLI), "fi") == false {
		// suffix check only; argv after fi would be the bug
		if i := strings.Index(OrcaResolveCLI, "fi"); strings.Contains(OrcaResolveCLI[i+2:], "agent list") {
			t.Fatalf("argv after fi: %q", OrcaResolveCLI)
		}
	}
}
