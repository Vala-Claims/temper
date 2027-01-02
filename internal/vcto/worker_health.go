package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
)

// WorkerHealthOptions controls one bounded, non-LLM inventory health pass.
type WorkerHealthOptions struct {
	WorkersPath string
	DryRun      bool
	ValidFor    time.Duration
	SparkURL    string
}

// WorkerHealth is the observable result for one inventory entry.
type WorkerHealth struct {
	ID       string `json:"id"`
	Agent    string `json:"agent"`
	Provider string `json:"provider"`
	Health   string `json:"health"`
	Reason   string `json:"reason,omitempty"`
}

// WorkerHealthReport is printed before any inventory write decision.
type WorkerHealthReport struct {
	ObservedAt time.Time      `json:"observed_at"`
	Ready      bool           `json:"ready"`
	DryRun     bool           `json:"dry_run"`
	Workers    []WorkerHealth `json:"workers"`
}

// RefreshWorkerHealth probes every worker without starting an agent or sending
// a prompt. Inventory is replaced atomically only when every worker is ready;
// a failed probe leaves the previous good inventory untouched.
func RefreshWorkerHealth(ctx context.Context, opts WorkerHealthOptions) (WorkerHealthReport, error) {
	if strings.TrimSpace(opts.WorkersPath) == "" {
		return WorkerHealthReport{}, fmt.Errorf("--workers path is required")
	}
	if opts.ValidFor <= 0 || opts.ValidFor > 24*time.Hour {
		return WorkerHealthReport{}, fmt.Errorf("--valid-for must be between 1s and 24h")
	}
	f, err := os.Open(opts.WorkersPath)
	if err != nil {
		return WorkerHealthReport{}, fmt.Errorf("open worker inventory: %w", err)
	}
	workers, err := ReadWorkerInventory(f)
	_ = f.Close()
	if err != nil {
		return WorkerHealthReport{}, err
	}
	if len(workers) == 0 {
		return WorkerHealthReport{}, fmt.Errorf("worker inventory has no workers")
	}

	now := time.Now().UTC()
	report := WorkerHealthReport{ObservedAt: now, DryRun: opts.DryRun, Ready: true, Workers: make([]WorkerHealth, 0, len(workers))}
	updated := make([]WorkerStatus, len(workers))
	client := &http.Client{Timeout: 5 * time.Second}
	var failed []string
	for i, w := range workers {
		health, reason := probeWorkerHealth(ctx, w, opts.SparkURL, client)
		report.Workers = append(report.Workers, WorkerHealth{
			ID: w.ID, Agent: w.Agent, Provider: w.Provider, Health: health, Reason: reason,
		})
		if health != "ready" {
			report.Ready = false
			failed = append(failed, w.ID+": "+reason)
		}
		w.Health, w.HealthReason = health, reason
		updated[i] = w
	}
	if !report.Ready {
		if opts.DryRun {
			return report, nil
		}
		return report, fmt.Errorf("worker health check failed (inventory preserved): %s", strings.Join(failed, "; "))
	}
	if opts.DryRun {
		return report, nil
	}
	for i := range updated {
		updated[i].ObservedAt = now
		updated[i].ValidForSeconds = int(opts.ValidFor / time.Second)
		updated[i].Health = "ready"
		updated[i].HealthReason = ""
	}
	if err := writeWorkerInventory(opts.WorkersPath, updated); err != nil {
		return report, fmt.Errorf("write worker inventory: %w", err)
	}
	return report, nil
}

func probeWorkerHealth(ctx context.Context, w WorkerStatus, sparkURL string, client *http.Client) (string, string) {
	if SSHWorkerFor(w).Remote() {
		binary, ok := remoteBinary(w.Agent)
		if !ok {
			return "unsupported", "no health probe for agent " + w.Agent
		}
		return probeRemoteHealth(ctx, w, binary)
	}
	name := strings.ToLower(strings.TrimSpace(w.Agent))
	var binary string
	switch name {
	case "codex":
		binary = "codex"
	case "claude", "claude-code":
		binary = "claude"
	case "cursor":
		binary = "cursor-agent"
	case "omp":
		binary = "omp"
	case "opencode":
		binary = "opencode"
	case "muse":
		binary = "muse"
	default:
		return "unsupported", "no health probe for agent " + w.Agent
	}
	if _, err := exec.LookPath(binary); err != nil {
		return "unavailable", "binary not found: " + binary
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	switch name {
	case "codex":
		if _, err := agent.ResolveCodexBuild(probeCtx); err != nil {
			return classifyProbeError(probeCtx, err, "ChatGPT login required or unavailable")
		}
	case "claude", "claude-code":
		if _, err := agent.ResolveClaudeBuild(probeCtx); err != nil {
			return classifyProbeError(probeCtx, err, "Claude subscription login required or unavailable")
		}
	case "cursor":
		if _, err := agent.ResolveCursorBuild(probeCtx); err != nil {
			return classifyProbeError(probeCtx, err, "Cursor browser login required or unavailable")
		}
	case "omp":
		if _, err := agent.ResolveOMPBuild(probeCtx); err != nil {
			return classifyProbeError(probeCtx, err, "omp CLI unavailable")
		}
	case "opencode":
		if _, err := agent.ResolveOpenCodeBuild(probeCtx); err != nil {
			return classifyProbeError(probeCtx, err, "opencode CLI unavailable")
		}
	case "muse":
		if _, err := agent.ResolveMuseBuild(probeCtx); err != nil {
			return classifyProbeError(probeCtx, err, "Muse CLI unsupported or unavailable")
		}
	}
	if strings.EqualFold(strings.TrimSpace(w.Provider), "spark") && strings.TrimSpace(sparkURL) != "" {
		if health, reason := probeSparkEndpoint(ctx, sparkURL, client); health != "" {
			return health, reason
		}
	}
	return "ready", ""
}

func classifyProbeError(ctx context.Context, err error, authReason string) (string, string) {
	if ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
		return "timeout", "health probe timed out"
	}
	if ctx.Err() == context.Canceled || errors.Is(err, context.Canceled) {
		return "timeout", "health probe canceled"
	}
	return "auth_failed", authReason
}

func probeSparkEndpoint(ctx context.Context, baseURL string, client *http.Client) (string, string) {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "unavailable", "provider endpoint URL invalid"
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || os.IsTimeout(err) {
			return "timeout", "provider endpoint timed out"
		}
		return "unavailable", "provider endpoint unreachable"
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "unavailable", fmt.Sprintf("provider endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "unavailable", "provider endpoint response unreadable"
	}
	var payload struct {
		Data []json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &payload) != nil || len(payload.Data) == 0 {
		return "unavailable", "provider endpoint advertised no models"
	}
	return "", ""
}

func writeWorkerInventory(path string, workers []WorkerStatus) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".workers-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	if err := enc.Encode(struct {
		Workers []WorkerStatus `json:"workers"`
	}{Workers: workers}); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func remoteBinary(agentName string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(agentName)) {
	case "codex":
		return "codex", true
	case "claude", "claude-code":
		return "claude", true
	case "cursor":
		return "cursor-agent", true
	case "omp":
		return "omp", true
	case "opencode":
		return "opencode", true
	case "muse":
		return "muse", true
	}
	return "", false
}
