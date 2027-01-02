package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
)

// OrcaAgentStates that occupy a machine: an agent mid-turn, blocked or
// waiting on a person. "done" agents are asleep and free.
var OrcaAgentStates = map[string]bool{"working": true, "blocked": true, "waiting": true}

// OrcaResolveCLI runs `orca agent list --json` on a host: a bare `orca`
// on PATH, else the server installer's `current` layout, else the first
// versioned install under ~/orca-server. The argv lives inside each
// branch; the `current` file is mode 644, so -f not -x. No host names.
const OrcaResolveCLI = `if command -v orca >/dev/null 2>&1; then orca agent list --json; elif [ -f "$HOME/.local/share/orca-server/current/orcad/out/cli/index.js" ]; then node "$HOME/.local/share/orca-server/current/orcad/out/cli/index.js" agent list --json; elif js=$(ls "$HOME"/orca-server/*/orcad/out/cli/index.js 2>/dev/null | head -1); [ -n "$js" ]; then node "$js" agent list --json; else exit 1; fi`

type orcaAgentList struct {
	Result struct {
		Agents []struct {
			OrcaSessionID string `json:"orcaSessionId"`
			Kind          string `json:"kind"`
			Agent         string `json:"agent"`
			State         string `json:"state"`
			WorktreeID    string `json:"worktreeId"`
			Workspace     string `json:"workspace"`
			Repo          string `json:"repo"`
			HostID        string `json:"hostId"`
			UpdatedAt     int64  `json:"updatedAt"`
		} `json:"agents"`
		Truncated bool `json:"truncated"`
	} `json:"result"`
}

// RemoteOccupancy probes each distinct ssh_host among workers and
// merges its occupying orca agents into the worker actives. Local
// workers are untouched; a probe that finds no CLI leaves actives
// as they were.
func RemoteOccupancy(ctx context.Context, workers []WorkerStatus) ([]WorkerStatus, error) {
	hosts := []string{}
	seen := map[string]bool{}
	for _, w := range workers {
		if w.SSHHost != "" && !seen[w.SSHHost] {
			seen[w.SSHHost] = true
			hosts = append(hosts, w.SSHHost)
		}
	}
	out := workers
	for _, host := range hosts {
		sessions, err := OrcaSessions(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("probe orca sessions on %s: %w", host, err)
		}
		out = ApplyRemoteOccupancy(out, host, sessions)
	}
	return out, nil
}

// OrcaSessions runs `orca agent list --json` on host (locally or over
// SSH) and returns one ExternalSession per occupying agent. The
// workspace field carries the worktreeId, since chat workspaces have
// no filesystem path; host-level occupancy is what dispatch gates on.
// A missing CLI returns no sessions, not an error. Unknown agent ids
// (pi, opencode2) keep their raw id and still count toward the host.
func OrcaSessions(ctx context.Context, host string) ([]ExternalSession, error) {
	var out string
	var err error
	if host == "" || host == "local" {
		out, err = runLocalShell(ctx, OrcaResolveCLI)
	} else {
		out, err = SSHWorker{Host: host}.Capture(ctx, OrcaResolveCLI)
	}
	if err != nil {
		return nil, nil
	}
	var list orcaAgentList
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("parse orca agent list on %s: %w", host, err)
	}
	now := time.Now().UTC()
	var sessions []ExternalSession
	for _, a := range list.Result.Agents {
		if !OrcaAgentStates[a.State] {
			continue
		}
		agentID := agent.TypeOf(a.Agent)
		if agentID == "" {
			agentID = agent.Normalize(a.Agent)
		}
		sessions = append(sessions, ExternalSession{
			Agent:      agentID,
			SessionID:  a.OrcaSessionID,
			Workspace:  a.WorktreeID,
			Label:      a.Workspace,
			ObservedAt: now,
			Host:       host,
			State:      a.State,
			Scoped:     a.Repo != "",
		})
	}
	return sessions, nil
}

func runLocalShell(ctx context.Context, shell string) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", shell)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}
