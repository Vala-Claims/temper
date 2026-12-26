# v0.8 plan: remote and multi-machine execution (VAL-5086)

Scoped plan against the current code. Roadmap status lives in
[ROADMAP.md](ROADMAP.md#v08--remote-and-multi-machine-execution-later-no-code);
this doc proposes phased tickets starting with an SSH/Tailscale worker
executor, keeping current VCTO runner compatibility.

## Current state

- **Workers are local exec entries.** `workers.json` describes each worker
  (id, identity, agent, provider, repos, roles, quota key, capacity,
  health). Eligibility (`workerEligibility` in
  `internal/vcto/dispatch.go`) checks quota/health/pause/role/repo/model;
  preferences (VAL-5081 ranked workers) reorder eligible picks. Nothing in
  the descriptor says *where* the worker runs — today everything runs on
  the runner host that executes dispatch.
- **Execution is host-local:** PR workers run via `internal/prsandbox`
  (bubblewrap) with a host-side deadline (VAL-5032); worktrees come from
  `internal/workspace` on the runner's disk; stale pruning bounds leaks
  (VAL-5083).
- **Coordination is already remote-safe in shape:** all cross-pass state
  lives in the ledger (claims with leases, reservations, quota windows,
  journaled outcomes). Expired leases are takeable atomically — the
  property that makes a worker on another machine safe to schedule.
- **A serve surface exists** (`internal/vcto/serve.go`): the snapshot HTTP
  endpoint. There is no job-execution API on it.

## Design constraints

1. **Ledger stays the only coordinator.** Remote workers never coordinate
   with each other; they hold claims from the same ledger. A remote host
   losing network mid-run degrades exactly like a local hang: lease
   expires, claim is taken over, outcome journals as failed/timed-out.
2. **Same eligibility, same gates.** `transport` is an executor property
   of the worker descriptor, invisible to selection except through
   health/quota evidence. No policy path may behave differently because a
   worker is remote.
3. **Deadline discipline travels.** Every remote execution carries the
   host-side deadline (VAL-5032): the dispatcher kills the transport
   session at the bound and reaps via the remote-host cleanup pattern
   (session close + recorded PID/process-group kill), never trusting the
   remote side to self-terminate.
4. **Additive config only.** `workers.json` gains optional fields;
   existing local entries decode unchanged. The r516-style shutdown stays
   expressible (health/pause) per remote worker.

## Phased tickets (draft)

### Phase 1: SSH worker executor (first)

- Worker descriptor gains optional `ssh_host`, `ssh_user`, `remote_dir`
  (checkout root on the remote), and `ssh_identity_file` (path, never
  inline key material). Absent `ssh_host` ⇒ local exec, as today.
- Execution transport: `ssh` batch mode streaming the same argv/stdin/
  stdout contract the local executor uses; worktree creation happens on
  the remote via the same git commands `internal/workspace` issues
  locally, parameterized by a command-runner seam (local vs ssh).
- Health: a lightweight probe (ssh connect + `true` + disk headroom in
  `remote_dir`) feeding the existing `health`/`observed_at` fields, so
  `doctor` and eligibility treat remote workers identically.
- Exit: a worker on a second host (e.g. a Tailscale-reachable Mac or VM)
  completes a review job end-to-end in preview+apply dispatch tests;
  killing the network mid-run shows lease takeover, not a wedge.

### Phase 2: Remote workspace server (daemon)

- Extend the existing serve surface with a job API: submit run spec
  (argv, worktree path/branch, env allowlist), stream events back, kill
  by run ID. Authenticated by a per-runner token file; bound to
  loopback/Tailscale interfaces only, refusing wildcard binds.
- The daemon owns remote worktrees and process supervision (deadline
  enforcement *in addition to* the dispatcher's, belt and suspenders),
  and reports resource telemetry (CPU/RAM/disk headroom, running agent
  inventory) into the worker health record.
- Temper CLI on the remote is installed/pinned by the operator; the
  daemon refuses command lines outside its worker-agent allowlist, so a
  stolen token cannot become a general shell.

### Phase 3: Alignment and resilience

- Resume/reconnect: runs are already event-sourced locally; remote runs
  stream events to the dispatcher hub, so a dropped connection reattaches
  to the event tail instead of restarting. Sleep/wake on the remote is
  handled by the same attach path plus lease expiry as the backstop.
- Per-machine inventory in `doctor`: agents/providers/models present,
  MCP/skills inventory (per the v0.7 plan's profile machinery), temper
  binary version vs the dispatcher's — version skew is a health signal,
  not a silent failure.
- Remote preview/port forwarding stays out of scope until a concrete
  need appears (dev-server previews are a v0.10 item).

## Security requirements

- SSH only with key auth (`IdentitiesOnly`, strict host-key checking
  against `known_hosts`); no password auth, no `StrictHostKeyChecking=no`.
- The daemon token is a file with 0600 permissions, rotatable by
  restart; tokens never travel in argv or logs.
- Remote `remote_dir` is wiped/leased like local worktrees: stale pruning
  (VAL-5083) extends over the transport, bounded by the same retention.
- No credential replication: Linear/GitHub tokens stay on the dispatcher
  host; remote workers receive only the job-scoped env allowlist. Output
  (diffs, comments) flows back through the dispatcher's guarded write
  paths, never written by the remote directly.

## Compatibility

- Local workers, current timers, and the spark runner layout are
  unchanged; a remote worker is an additional `workers.json` entry.
- Policy files gain no remote-specific keys in phase 1; per-route
  concurrency (v0.11 slice 1) composes with remote capacity later.

## Non-goals

- No Kubernetes/cloud scheduler abstraction — SSH + one daemon is the
  whole surface.
- No cross-machine worktree sharing or distributed git tricks; each
  machine owns its checkout, git syncs branches as it does today.
- No daemon exposure beyond loopback/Tailscale.
