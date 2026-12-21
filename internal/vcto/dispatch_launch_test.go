package vcto

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/store"
)

func TestNativeDispatchLaunchCompletesAndDoesNotReplay(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-m", "fixture")
	git("remote", "add", "origin", "git@github.com:demo/api.git")
	if _, _, err := dispatchCheckout(ctx, dir, "demo/other"); err == nil {
		t.Fatal("accepted mismatched remote")
	}
	root, base, err := dispatchCheckout(ctx, dir, "demo/api")
	if err != nil {
		t.Fatal(err)
	}
	l, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	now := time.Date(2026, 11, 18, 6, 0, 0, 0, time.UTC)
	var snapshot hermesQuotaSnapshot
	if err := json.Unmarshal([]byte(`{"fetched_at":"2026-11-18T05:55:00Z","providers":{"ollama":{"windows":[{"used_percent":0,"reset_at":"2026-11-19T00:00:00Z"}]}}}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	input := dispatchInput{Request: DispatchRequest{Repo: "demo/api", Role: "build"}, Workers: []WorkerStatus{{ID: "ollama", Identity: "worker", Agent: "native", Provider: "ollama-cloud", HermesQuotaKey: "ollama", Repos: []string{"demo/api"}, Roles: []string{"build"}, Health: "ready", ObservedAt: now, ValidForSeconds: 60, Capacity: 1}}}
	cfg := config.Defaults()
	var calls atomic.Int32
	p := &provider.Mock{Name: "ollama-cloud", Handler: func(req provider.Request) provider.Result {
		calls.Add(1)
		if req.Model != "model" {
			t.Errorf("unexpected model %q", req.Model)
		}
		return provider.Result{Content: "done"}
	}}
	execute := func(ctx context.Context) (store.Run, error) {
		return executePinnedNative(ctx, cfg, root, base, "model", "fixture", p)
	}
	quota := DispatchQuota{snapshot: snapshot}
	first, err := launchReservedNative(ctx, l, cfg, input, quota, "stable-job", "ollama", now, execute)
	if err != nil || first.RunID == "" || first.State != run.StateCompleted {
		t.Fatalf("unexpected launch: %+v, %v", first, err)
	}
	store, err := run.Open(cfg, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r, err := store.Store.GetRun(ctx, first.RunID)
	if err != nil || r.Provider != "ollama-cloud" || !filepath.IsAbs(r.Workspace) || r.Workspace == root || filepath.Base(r.Workspace) != first.RunID {
		t.Fatalf("unexpected persisted run: %+v, %v", r, err)
	}
	replay, err := launchReservedNative(ctx, l, cfg, input, quota, "stable-job", "ollama", now, execute)
	if err != nil || replay.Decision.State != "already_reserved" || calls.Load() != 1 {
		t.Fatalf("unexpected replay: %+v, %v, calls=%d", replay, err, calls.Load())
	}
}
