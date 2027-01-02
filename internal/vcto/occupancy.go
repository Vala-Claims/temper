package vcto

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
)

const occupancyProbeTimeout = 3 * time.Second

// liveSessionPicks probes running IDE and sidecar sessions. Overridden in tests.
var liveSessionPicks = func(ctx context.Context, filterAgent string) ([]agent.SessionPick, error) {
	return agent.LiveSessionPicks(ctx, filterAgent)
}

// ExternalSession is one live agent session observed on this machine. It is
// not a Temper run — occupancy only, never written to the run store.
type ExternalSession struct {
	Agent      string    `json:"agent"`
	SessionID  string    `json:"session_id,omitempty"`
	Workspace  string    `json:"workspace,omitempty"`
	Label      string    `json:"label,omitempty"`
	Preview    string    `json:"preview,omitempty"`
	ObservedAt time.Time `json:"observed_at"`
	Scoped     bool      `json:"scoped"`
	Host       string    `json:"host,omitempty"`  // ssh host when probed remotely; "" is this machine
	State      string    `json:"state,omitempty"` // orca state: working, blocked or waiting
}

// OccupancyReport is the JSON shape for `temper vcto workers probe`.
type OccupancyReport struct {
	ObservedAt       time.Time         `json:"observed_at"`
	Checkout         string            `json:"checkout"`
	ExternalSessions []ExternalSession `json:"external_sessions"`
	Workers          []WorkerSummary   `json:"workers,omitempty"`
}

// ProbeExternalSessions lists live sessions and marks which lie under checkout.
func ProbeExternalSessions(ctx context.Context, checkoutRoot string) ([]ExternalSession, error) {
	checkout, err := absCheckout(checkoutRoot)
	if err != nil {
		return nil, err
	}
	if checkout == "" {
		return nil, fmt.Errorf("checkout root is required")
	}
	probeCtx, cancel := context.WithTimeout(ctx, occupancyProbeTimeout)
	defer cancel()
	picks, err := liveSessionPicks(probeCtx, "")
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := make([]ExternalSession, 0, len(picks))
	for _, p := range picks {
		scoped := sessionUnderCheckout(p.Workspace, checkout)
		out = append(out, ExternalSession{
			Agent:      agent.Normalize(p.Agent),
			SessionID:  p.SessionID,
			Workspace:  p.Workspace,
			Label:      p.Label,
			Preview:    p.Preview,
			ObservedAt: now,
			Scoped:     scoped,
		})
	}
	return out, nil
}

// ApplyOccupancy raises worker Active for enrolled workers when scoped external
// sessions match the worker's agent type. Scoped counts are per agent, not per
// worker ID. Workers not enrolled for repo are unchanged.
func ApplyOccupancy(workers []WorkerStatus, repo, checkout string, sessions []ExternalSession) []WorkerStatus {
	if len(workers) == 0 || len(sessions) == 0 {
		return workers
	}
	checkout, err := absCheckout(checkout)
	if err != nil || checkout == "" {
		return workers
	}
	perAgent := scopedCountsByAgent(sessions, checkout)
	if len(perAgent) == 0 {
		return workers
	}
	out := append([]WorkerStatus(nil), workers...)
	for i := range out {
		if !workerEnrolledForRepo(out[i], repo) {
			continue
		}
		key := agent.TypeOf(out[i].Agent)
		if key == "" {
			key = agent.Normalize(out[i].Agent)
		}
		if n, ok := perAgent[key]; ok && n > out[i].Active {
			out[i].Active = n
		}
	}
	return out
}

// ApplyRemoteOccupancy raises Active on every worker on host by the
// number of occupying orca agents on that host, so one machine's
// capacity is shared across all its agent rows. A worker on another
// host is untouched.
func ApplyRemoteOccupancy(workers []WorkerStatus, host string, sessions []ExternalSession) []WorkerStatus {
	n := 0
	for _, s := range sessions {
		if s.Host == host && OrcaAgentStates[s.State] {
			n++
		}
	}
	if n == 0 {
		return workers
	}
	out := append([]WorkerStatus(nil), workers...)
	for i := range out {
		if out[i].SSHHost != host {
			continue
		}
		out[i].Active += n
	}
	return out
}
func scopedCountsByAgent(sessions []ExternalSession, checkout string) map[string]int {
	counts := map[string]int{}
	for _, s := range sessions {
		if !s.Scoped && !sessionUnderCheckout(s.Workspace, checkout) {
			continue
		}
		if !s.Scoped {
			continue
		}
		key := agent.TypeOf(s.Agent)
		if key == "" {
			key = agent.Normalize(s.Agent)
		}
		counts[key]++
	}
	return counts
}

func workerEnrolledForRepo(w WorkerStatus, repo string) bool {
	if repo == "" {
		return true
	}
	return slicesContainsFold(w.Repos, repo)
}

func slicesContainsFold(list []string, repo string) bool {
	for _, r := range list {
		if strings.EqualFold(r, repo) {
			return true
		}
	}
	return false
}

func absCheckout(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", nil
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		resolved = abs
	}
	return filepath.Clean(resolved), nil
}

// sessionUnderCheckout reports whether workspace is the checkout root or a
// subdirectory. Empty workspace never scopes — it is shown in the UI only.
func sessionUnderCheckout(workspace, checkout string) bool {
	workspace = strings.TrimSpace(workspace)
	checkout = strings.TrimSpace(checkout)
	if workspace == "" || checkout == "" {
		return false
	}
	ws, err := absCheckout(workspace)
	if err != nil {
		ws = filepath.Clean(workspace)
	}
	root, err := absCheckout(checkout)
	if err != nil {
		root = filepath.Clean(checkout)
	}
	if ws == root {
		return true
	}
	rel, err := filepath.Rel(root, ws)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if strings.HasPrefix(rel, "..") {
		return false
	}
	return !strings.Contains(rel, "..")
}
