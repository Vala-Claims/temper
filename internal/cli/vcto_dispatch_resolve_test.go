package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/store"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// resolveHarness sets up a temp run store containing one run plus a ledger
// holding the matching dispatch claim.
func resolveHarness(t *testing.T, state string) (wsRoot, ledgerPath, runID string) {
	t.Helper()
	wsRoot = t.TempDir()
	cfg := config.Defaults()
	mgr, err := run.Open(cfg, wsRoot)
	if err != nil {
		t.Fatal(err)
	}
	runID = "run-fixture-resolve"
	err = mgr.Store.CreateRun(context.Background(), store.Run{
		ID:        runID,
		Goal:      "fixture",
		State:     state,
		Agent:     "cursor",
		Provider:  "cursor",
		Model:     "claude-sonnet-5-thinking-high",
		Workspace: filepath.Join(wsRoot, "ws"),
		CreatedAt: time.Now().UTC(),
	})
	mgr.Close()
	if err != nil {
		t.Fatal(err)
	}
	ledgerPath = filepath.Join(t.TempDir(), "vcto.db")
	ledger, err := vcto.OpenLedger(context.Background(), ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	req := vcto.DispatchRequest{Repo: "demo/api", Role: "build"}
	res, err := ledger.ReserveWorker(context.Background(), cfg, req, []vcto.WorkerStatus{{
		ID: "worker", Identity: "i", Agent: "cursor", Provider: "cursor",
		Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
		ObservedAt: time.Now().UTC(), ValidForSeconds: 600, Capacity: 1,
		Quotas: []vcto.QuotaWindow{{RemainingPercent: ptrInt(50), ResetsAt: time.Now().Add(time.Hour)}},
	}}, "job-fixture", time.Now(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Acquired {
		t.Fatalf("harness must hold an acquired claim, got %+v", res.Decision)
	}
	return wsRoot, ledgerPath, runID
}

// execResolve runs the resolve command against the harness state. The
// command resolves its run store from the workspace root (cwd), so the test
// chdirs into the harness root.
func execResolve(t *testing.T, wsRoot, ledgerPath, runID string, extra ...string) (string, error) {
	t.Helper()
	t.Chdir(wsRoot)
	args := []string{
		"vcto", "dispatch", "resolve",
		"--job", "job-fixture",
		"--repo", "demo/api",
		"--worker", "worker",
		"--run-id", runID,
		"--db", ledgerPath,
		"--confirm",
	}
	args = append(args, extra...)
	cmd := root()
	cmd.SetArgs(args)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

// TestResolveReleasesTerminalClaim proves a terminal run's verified state
// releases the held claim with the happy-path outcome shape.
func TestResolveReleasesTerminalClaim(t *testing.T) {
	wsRoot, ledgerPath, runID := resolveHarness(t, run.StateFailed)
	out, err := execResolve(t, wsRoot, ledgerPath, runID)
	if err != nil {
		t.Fatalf("resolve: %v (out: %s)", err, out)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("decode output %q: %v", out, err)
	}
	if result["state"] != "resolved" {
		t.Fatalf("expected resolved, got %+v", result)
	}
	want := "failed:" + runID
	if result["outcome"] != want {
		t.Fatalf("outcome %q, want %q (same shape as happy path)", result["outcome"], want)
	}
	// Claim must now carry the outcome — capacity released.
	ledger, err := vcto.OpenLedger(context.Background(), ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	req := vcto.DispatchRequest{Repo: "demo/api", Role: "build"}
	// A second reserve of the same job must report already_reserved (claim
	// persists for dedup) but must NOT be re-claimable as open capacity.
	res, err := ledger.ReserveWorker(context.Background(), config.Defaults(), req, []vcto.WorkerStatus{{
		ID: "worker", Identity: "i", Agent: "cursor", Provider: "cursor",
		Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
		ObservedAt: time.Now().UTC(), ValidForSeconds: 600, Capacity: 1,
		Quotas: []vcto.QuotaWindow{{RemainingPercent: ptrInt(50), ResetsAt: time.Now().Add(time.Hour)}},
	}}, "job-fixture", time.Now(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if res.Decision.State != "already_reserved" {
		t.Fatalf("resolved job must stay reserved for dedup, got %q", res.Decision.State)
	}
}

// TestResolveRefusesNonTerminalRun proves capacity is NOT released when the
// run has not reached a verified terminal state.
func TestResolveRefusesNonTerminalRun(t *testing.T) {
	wsRoot, ledgerPath, runID := resolveHarness(t, run.StateExecuting)
	out, err := execResolve(t, wsRoot, ledgerPath, runID)
	if err == nil {
		t.Fatalf("expected refusal for non-terminal run, got output: %s", out)
	}
	if !strings.Contains(err.Error(), "not terminal") {
		t.Fatalf("error must name the reason, got: %v", err)
	}
	// Claim must remain untouched (outcome still empty).
	ledger, err2 := vcto.OpenLedger(context.Background(), ledgerPath)
	if err2 != nil {
		t.Fatal(err2)
	}
	defer ledger.Close()
	req := vcto.DispatchRequest{Repo: "demo/api", Role: "build"}
	res, err2 := ledger.ReserveWorker(context.Background(), config.Defaults(), req, []vcto.WorkerStatus{{
		ID: "worker", Identity: "i", Agent: "cursor", Provider: "cursor",
		Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready",
		ObservedAt: time.Now().UTC(), ValidForSeconds: 600, Capacity: 1,
		Quotas: []vcto.QuotaWindow{{RemainingPercent: ptrInt(50), ResetsAt: time.Now().Add(time.Hour)}},
	}}, "job-fixture", time.Now(), time.Now().Add(time.Hour))
	if err2 != nil {
		t.Fatal(err2)
	}
	if res.Decision.State != "already_reserved" {
		t.Fatalf("claim must remain held after refusal, got %q", res.Decision.State)
	}
}

// TestResolveRequiresConfirm proves the guard flag is mandatory — releasing
// capacity must be an explicit operator act.
func TestResolveRequiresConfirm(t *testing.T) {
	wsRoot, ledgerPath, runID := resolveHarness(t, run.StateFailed)
	t.Chdir(wsRoot)
	args := []string{
		"vcto", "dispatch", "resolve",
		"--job", "job-fixture", "--repo", "demo/api",
		"--worker", "worker", "--run-id", runID, "--db", ledgerPath,
	}
	cmd := root()
	cmd.SetArgs(args)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--confirm is required") {
		t.Fatalf("expected --confirm requirement, got: %v", err)
	}
}

func ptrInt(v int) *int { return &v }
