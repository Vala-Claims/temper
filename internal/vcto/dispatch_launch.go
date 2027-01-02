package vcto

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/store"
)

// LaunchResult records the reserved route and, when available, its Temper run.
type LaunchResult struct {
	Decision  DispatchDecision `json:"decision"`
	RunID     string           `json:"run_id,omitempty"`
	State     string           `json:"state,omitempty"`
	Workspace string           `json:"workspace,omitempty"`
}

// LaunchDispatch runs one explicitly authorized worker. ConfirmCursorAddOnOK
// records the operator's confirmation that a Cursor model billed to Cursor's
// untracked add-on usage cap may run anyway.
func LaunchDispatch(ctx context.Context, ledger *Ledger, cfg config.Config, fixture io.Reader, quota DispatchQuota, root, job, worker, model, goal string, confirmCursorAddOnOK bool) (LaunchResult, error) {
	input, err := readDispatchInput(fixture)
	if err != nil {
		return LaunchResult{}, err
	}
	return launchDispatch(ctx, ledger, cfg, input, quota, root, job, worker, model, goal, confirmCursorAddOnOK, nil)
}

// Only verified PR jobs may launch a review. Generic dispatch retains its
// build/acceptance contract and always starts from the checkout's HEAD.
func launchDispatch(ctx context.Context, ledger *Ledger, cfg config.Config, input dispatchInput, quota DispatchQuota, root, job, worker, model, goal string, confirmCursorAddOnOK bool, pr *prExecution) (LaunchResult, error) {
	review := input.Request.Role == "review" && pr != nil
	if review && strings.TrimSpace(input.Request.Builder) == "" {
		return LaunchResult{}, fmt.Errorf("PR review requires the builder identity")
	}
	if (!review && input.Request.Role != "build" && input.Request.Role != "acceptance") || !teamPattern.MatchString(worker) || strings.TrimSpace(model) == "" || strings.TrimSpace(goal) == "" {
		return LaunchResult{}, fmt.Errorf("launch requires a build or acceptance job, worker, model and operator-provided goal")
	}
	if input.Request.Role == "acceptance" && strings.TrimSpace(input.Request.Builder) == "" {
		return LaunchResult{}, fmt.Errorf("acceptance launches require the builder identity so the acceptance runner is independent of the build worker")
	}
	var selected *WorkerStatus
	for i := range input.Workers {
		if input.Workers[i].ID == worker {
			selected = &input.Workers[i]
			break
		}
	}
	if selected == nil {
		return LaunchResult{}, fmt.Errorf("unknown worker %q", worker)
	}
	sw := SSHWorkerFor(*selected)
	var base string
	var err error
	// dispatcherRoot stays the local root: the remote branch replaces
	// root with the remote checkout, but run journaling stays local.
	dispatcherRoot := root
	if sw.Remote() {
		if health, reason := probeRemoteHealth(ctx, *selected, remoteBinaryOr(selected.Agent)); health != "ready" {
			return LaunchResult{}, fmt.Errorf("%s: %s", health, reason)
		}
		root, base, err = dispatchCheckoutRemote(ctx, sw, input.Request.Repo)
	} else {
		root, base, err = dispatchCheckout(ctx, root, input.Request.Repo)
	}
	if err != nil {
		return LaunchResult{}, err
	}
	if pr != nil && !sw.Remote() {
		pinnedHead := pr.job.Head
		if !gitHubHead.MatchString(pinnedHead) {
			return LaunchResult{}, fmt.Errorf("invalid pinned head")
		}
		if err := exec.CommandContext(ctx, "git", "-C", root, "cat-file", "-e", pinnedHead+"^{commit}").Run(); err != nil {
			return LaunchResult{}, fmt.Errorf("unavailable PR head: %w", err)
		}
		base = pinnedHead
	}
	// Muse workers get their quota from the Muse subscription rather than the Hermes cache,
	// so swap the dispatch quota in before scoring the pool.
	for _, w := range input.Workers {
		if w.ID == worker && w.Agent == "muse" {
			museQuota, err := ReadMuseDispatchQuota(ctx)
			if err != nil {
				return LaunchResult{}, err
			}
			quota = museQuota
			break
		}
	}
	// Pauses are the operator's stop control: an explicit launch is refused
	// hard (pre-reservation) rather than left queued behind a pause.
	pauses, err := ledger.ActivePauses(ctx, time.Now())
	if err != nil {
		return LaunchResult{}, err
	}
	if reason, blocked := PauseBlocksDispatch(pauses, input.Request.Repo, worker, time.Now()); blocked {
		return LaunchResult{}, fmt.Errorf("launch refused: %s", reason)
	}
	if !sw.Remote() {
		if sessions, probeErr := ProbeExternalSessions(ctx, root); probeErr != nil {
			return LaunchResult{}, fmt.Errorf("probe external sessions: %w", probeErr)
		} else {
			input.Workers = ApplyOccupancy(input.Workers, input.Request.Repo, root, sessions)
		}
	}
	pool, err := launchPool(input, quota, worker, time.Now())
	if err != nil {
		return LaunchResult{}, err
	}
	if err := checkSparkModel(pool[0], model); err != nil {
		return LaunchResult{}, err
	}
	if sw.Remote() {
		if pr != nil {
			return LaunchResult{}, fmt.Errorf("PR jobs do not run on remote workers yet: %s", sw.HostTag())
		}
		if pool[0].Agent == "native" {
			return LaunchResult{}, fmt.Errorf("remote workers require a foreground build adapter, not native")
		}
		return launchReserved(ctx, ledger, cfg, input.Request, pool, job, worker, time.Now(), func(ctx context.Context) (store.Run, error) {
			ws, err := prepareRemoteWorktree(ctx, sw, job, base)
			if err != nil {
				return store.Run{}, err
			}
			// The run is journaled in the dispatcher's own store: the
			// remote host only executes, it does not own run history.
			mgr, err := run.Open(cfg, dispatcherRoot)
			if err != nil {
				return store.Run{}, err
			}
			defer mgr.Close()
			r := store.Run{ID: job, Goal: goal, State: run.StateExecuting, Agent: pool[0].Agent, Provider: pool[0].Provider, Model: model, Workspace: ws, CreatedAt: time.Now().UTC()}
			if err := mgr.Store.CreateRun(ctx, r); err != nil {
				return store.Run{}, err
			}
			remote := SSHWorker{Host: sw.Host, User: sw.User, RemoteDir: ws, IdentityFile: sw.IdentityFile, KnownHostsFile: sw.KnownHostsFile, Runner: sw.Runner, RunnerCapture: sw.RunnerCapture}
			if err := remote.Run(ctx, remoteBuildCommand(remote, model, goal, pool[0].Agent)); err != nil {
				// A failed remote run is terminal: leave it failed so
				// the reservation can be released, not held unverified.
				r.State = run.StateFailed
				if uerr := mgr.Store.UpdateRun(context.WithoutCancel(ctx), r); uerr != nil {
					// Journal update failed too: outcome is unverified,
					// keep the executing row and the reservation.
					r.State = run.StateExecuting
				}
				return r, err
			}
			check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			r.State = run.StateCompleted
			if err := mgr.Store.UpdateRun(check, r); err != nil {
				return store.Run{ID: job}, err
			}
			return mgr.Store.GetRun(check, job)
		})
	}
	if pr != nil {
		if decision, err := SelectWorkerGated(cfg, input.Request, pool, time.Now(), pauses); err != nil || decision.Selected == nil {
			return LaunchResult{Decision: decision}, err
		}
		execute, err := pr.resolve(ctx, pool[0], model)
		if err != nil {
			return LaunchResult{}, err
		}
		return launchReserved(ctx, ledger, cfg, input.Request, pool, job, worker, time.Now(), func(ctx context.Context) (store.Run, error) {
			action := pr.job.Action
			if pr.dispatchAction != "" {
				action = pr.dispatchAction
			}
			return executeForegroundBuild(ctx, cfg, root, base, model, goal, pool[0], execute, pr.identity, action)
		})
	}
	if pool[0].Agent != "native" {
		if decision, err := SelectWorkerGated(cfg, input.Request, pool, time.Now(), pauses); err != nil || decision.Selected == nil {
			return LaunchResult{Decision: decision}, err
		}
		var execute func(context.Context, string, string, string) error
		switch pool[0].Agent {
		case "claude-code":
			claude, err := agent.ResolveClaudeBuild(ctx)
			if err != nil {
				return LaunchResult{}, err
			}
			execute = claude.Execute
		case "cursor":
			// The model gate runs here, after worker selection confirms the
			// launch would happen, but before the reservation is taken so a
			// refused model never spends a reservation cycle.
			if err := agent.GateCursorModel(model, confirmCursorAddOnOK); err != nil {
				return LaunchResult{}, err
			}
			cursor, err := agent.ResolveCursorBuild(ctx)
			if err != nil {
				return LaunchResult{}, err
			}
			execute = cursor.Execute
		case "codex":
			codex, err := agent.ResolveCodexBuild(ctx)
			if err != nil {
				return LaunchResult{}, err
			}
			execute = codex.Execute
		case "muse":
			muse, err := agent.ResolveMuseBuild(ctx)
			if err != nil {
				return LaunchResult{}, err
			}
			execute = muse.Execute
		case "opencode":
			opencode, err := agent.ResolveOpenCodeBuild(ctx)
			if err != nil {
				return LaunchResult{}, err
			}
			execute = opencode.Execute
		case "omp":
			omp, err := agent.ResolveOMPBuild(ctx)
			if err != nil {
				return LaunchResult{}, err
			}
			execute = omp.Execute
		default:
			return LaunchResult{}, fmt.Errorf("unsupported foreground build adapter %q", pool[0].Agent)
		}
		return launchReserved(ctx, ledger, cfg, input.Request, pool, job, worker, time.Now(), func(ctx context.Context) (store.Run, error) {
			return executeForegroundBuild(ctx, cfg, root, base, model, goal, pool[0], execute, nil, "")
		})
	}
	pc, ok := cfg.Providers["ollama-cloud"]
	if ok && (pc.Type != "ollama" || (pc.URL != "" && pc.URL != provider.OllamaCloudURL) || (pc.CloudURL != "" && pc.CloudURL != provider.OllamaCloudURL)) {
		return LaunchResult{}, fmt.Errorf("native dispatch requires the official Ollama Cloud endpoint")
	}
	p, err := provider.FromConfig(cfg, "ollama-cloud")
	if err != nil {
		return LaunchResult{}, err
	}
	return launchReservedNative(ctx, ledger, cfg, input, quota, job, worker, time.Now(), func(ctx context.Context) (store.Run, error) {
		return executePinnedNative(ctx, cfg, root, base, model, goal, p)
	})
}

func executePinnedNative(ctx context.Context, cfg config.Config, root, base, model, goal string, p provider.Provider) (store.Run, error) {
	cfg.Reflex.Mode = config.ReflexOff
	off := false
	cfg.Reflex.Judge.Enabled = &off
	mgr, err := run.Open(cfg, root)
	if err != nil {
		return store.Run{}, err
	}
	defer mgr.Close()
	result, runErr := mgr.Execute(ctx, run.Options{Root: root, BaseBranch: base, Goal: goal, Agent: "native", Provider: "ollama-cloud", Model: model, Prov: p, PinnedNative: true, Plain: true})
	if result.ID == "" {
		return result, runErr
	}
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	persisted, err := mgr.Store.GetRun(check, result.ID)
	if err != nil {
		return store.Run{ID: result.ID}, fmt.Errorf("could not verify persisted run: %w", err)
	}
	return persisted, runErr
}

func launchReservedNative(ctx context.Context, ledger *Ledger, cfg config.Config, input dispatchInput, quota DispatchQuota, job, worker string, now time.Time, execute func(context.Context) (store.Run, error)) (LaunchResult, error) {
	pool, err := launchPool(input, quota, worker, now)
	if err != nil {
		return LaunchResult{}, err
	}
	return launchReserved(ctx, ledger, cfg, input.Request, pool, job, worker, now, execute)
}

// An OMP worker declared as Spark must not use OMP's fuzzy model matching.
func checkSparkModel(w WorkerStatus, model string) error {
	if w.Agent == "omp" && w.Provider == "spark" {
		name, ok := strings.CutPrefix(model, "spark/")
		if !ok || strings.TrimSpace(name) == "" || strings.ContainsAny(name, ", \t\n") {
			return fmt.Errorf("Spark worker requires an explicit spark/MODEL")
		}
	}
	return nil
}

func launchPool(input dispatchInput, quota DispatchQuota, worker string, now time.Time) ([]WorkerStatus, error) {
	var pool []WorkerStatus
	for _, w := range input.Workers {
		if w.ID != worker {
			continue
		}
		if !(w.Agent == "native" && w.Provider == "ollama-cloud" && w.HermesQuotaKey == "ollama") &&
			!(w.Agent == "codex" && w.Provider == "openai" && w.HermesQuotaKey == "openai-codex") &&
			!(w.Agent == "cursor" && w.Provider == "cursor" && w.HermesQuotaKey == "cursor") &&
			!(w.Agent == "claude-code" && w.Provider == "anthropic" && w.HermesQuotaKey == "anthropic") &&
			!(w.Agent == "muse" && w.Provider == "meta" && w.HermesQuotaKey == "muse") &&
			!(w.Agent == "opencode" && w.Provider == "opencode" && w.HermesQuotaKey == "opencode") &&
			!(w.Agent == "omp" && (w.Provider == "omp" || w.Provider == "spark") && w.HermesQuotaKey == "omp") {
			return nil, fmt.Errorf("launch requires a matched adapter, provider and quota entry: native/ollama-cloud/ollama, codex/openai/openai-codex, cursor/cursor/cursor, claude-code/anthropic/anthropic, muse/meta/muse, opencode/opencode/opencode, omp/omp/omp, or omp/spark/omp")
		}
		quota.apply(&w, now)
		pool = append(pool, w)
	}
	if len(pool) != 1 {
		return nil, fmt.Errorf("expected one explicitly selected worker")
	}
	return pool, nil
}

func launchReserved(ctx context.Context, ledger *Ledger, cfg config.Config, req DispatchRequest, pool []WorkerStatus, job, worker string, now time.Time, execute func(context.Context) (store.Run, error)) (LaunchResult, error) {
	reserved, err := ledger.ReserveWorker(ctx, cfg, req, pool, job, now, now.Add(time.Hour))
	if err != nil {
		return LaunchResult{}, err
	}
	result := LaunchResult{Decision: reserved.Decision}
	if !reserved.Acquired {
		return result, nil
	}
	r, runErr := execute(ctx)
	result.RunID, result.State, result.Workspace = r.ID, r.State, r.Workspace
	if r.ID == "" || (r.State != run.StateCompleted && r.State != run.StateFailed && r.State != run.StateCancelled) {
		return result, fmt.Errorf("run outcome unverified; reservation retained (%w)", runErr)
	}
	// Use a bounded independent context to record a run that terminated on cancellation.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	ok, err := ledger.FinishDispatch(finishCtx, req, job, worker, r.State+":"+r.ID)
	if err != nil || !ok {
		return result, fmt.Errorf("could not record terminal run; inspect reservation before retrying (%v)", err)
	}
	return result, runErr
}

func dispatchCheckout(ctx context.Context, root, repo string) (string, string, error) {
	if _, err := Enroll([]string{repo}, []string{"dispatch"}); err != nil {
		return "", "", err
	}
	if root == "" {
		return "", "", fmt.Errorf("checkout root is required")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	git := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	top, err := git("rev-parse", "--show-toplevel")
	if err != nil || top != root {
		return "", "", fmt.Errorf("checkout must be the root of a Git repository")
	}
	remote, err := git("remote", "get-url", "origin")
	if err != nil {
		return "", "", fmt.Errorf("checkout must have a GitHub origin")
	}
	matched := false
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/"} {
		if path, ok := strings.CutPrefix(remote, prefix); ok && strings.EqualFold(strings.TrimSuffix(path, ".git"), repo) {
			matched = true
		}
	}
	if !matched {
		return "", "", fmt.Errorf("checkout origin does not match the enrolled GitHub repository")
	}
	base, err := git("rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || !gitHubHead.MatchString(base) {
		return "", "", fmt.Errorf("checkout has no valid HEAD commit")
	}
	return root, base, nil
}

// dispatchCheckoutRemote verifies a remote checkout with the same
// checks as dispatchCheckout, through SSHWorker.Git. It returns the
// remote root and base commit; local dispatchCheckout is untouched.
func dispatchCheckoutRemote(ctx context.Context, w SSHWorker, repo string) (string, string, error) {
	if !w.Remote() {
		return "", "", fmt.Errorf("remote checkout requires ssh_host")
	}
	if _, err := Enroll([]string{repo}, []string{"dispatch"}); err != nil {
		return "", "", err
	}
	top, err := w.Git(ctx, "rev-parse", "--show-toplevel")
	if err != nil || top != w.RemoteDir {
		return "", "", fmt.Errorf("remote checkout must be the root of a Git repository")
	}
	remote, err := w.Git(ctx, "remote", "get-url", "origin")
	if err != nil {
		return "", "", fmt.Errorf("remote checkout must have a GitHub origin")
	}
	matched := false
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/"} {
		if path, ok := strings.CutPrefix(remote, prefix); ok && strings.EqualFold(strings.TrimSuffix(path, ".git"), repo) {
			matched = true
		}
	}
	if !matched {
		return "", "", fmt.Errorf("remote checkout origin does not match the enrolled GitHub repository")
	}
	base, err := w.Git(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || !gitHubHead.MatchString(base) {
		return "", "", fmt.Errorf("remote checkout has no valid HEAD commit")
	}
	return w.RemoteDir, base, nil
}
