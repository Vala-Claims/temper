# Architecture

## Product decision

Two products share this repo, and VCTO is the one that ships. Agent
supervision (`internal/run`, `internal/reflex`, `internal/arbiter`,
`internal/evaluator`) is the engine; `internal/vcto` is the product surface
that drives it against GitHub and Linear, owns the ledger, and is what the
dashboard and timers run. Measured at `3252184`, `internal/vcto` is about
44k LOC (14.5k in tests) against about 8k for the supervision packages, and
only `internal/cli` and `internal/tui` import `vcto`. Supervision work is
engine work; VCTO work is product work, and new user-facing behaviour
belongs in `vcto` unless it changes how an agent is supervised.

### Allowed dependencies

- `internal/vcto` may import `internal/run`, `internal/arbiter`,
  `internal/agent`, `internal/provider`, `internal/prsandbox`,
  `internal/config`, `internal/store` and `internal/workspace`.
- `internal/run` may import `internal/reflex`, `internal/arbiter`,
  `internal/evaluator` and `internal/agent`. `internal/reflex`,
  `internal/arbiter` and `internal/evaluator` import none of `run`, `vcto`
  or each other.
- Nothing in `internal/run`, `internal/reflex`, `internal/arbiter` or
  `internal/evaluator` imports `internal/vcto`. Only `internal/cli` and
  `internal/tui` do.

A future split into separate repos must preserve these arrows; file the
split separately (see VAL-6101).

## Design goals

1. Supervise any coding agent without requiring it to be rewritten for Temper.
2. Treat model providers and coding agents as separate abstractions.
3. Make observable progress measurable.
4. Make every execution replayable and inspectable.
5. Keep local models first-class.
6. Allow routing and recovery policies to evolve independently from agents.
7. Prefer deterministic infrastructure around nondeterministic models.

## High-level system

The macOS dashboard runs a **local CLI subprocess**. A Linux timer can invoke the same Go commands without Swift, a running Mac or a dashboard server. A Mac does not control a remote timer or see its ledger merely because both machines use the same Linear workspace.

```mermaid
flowchart TB
    Shell[Terminal or timer] --> CLI[Go CLI: internal/cli]
    App[SwiftUI: desktop/App] --> Client[TemperCore: TemperCLI]
    Client -->|local temper vcto process| CLI
    CLI -->|run or TUI| Run[internal/run]
    Run <--> Agents[Agent adapters and providers]
    Run <--> Reflex[Evaluator and arbiter]
    Run --> Events[(Run history: temper.db)]
    CLI -->|vcto| V[internal/vcto]
    V <--> Services[GitHub, Linear MCP, Slack]
    V <--> Ledger[(Local ledger: vcto.db)]
    V -->|sync| Snapshot[dashboard-snapshot.json]
    Snapshot --> Swift[Swift models: TemperCore]
    CLI -->|command output| Client
    Client -->|action results| Swift
    Swift --> App
```

`internal/cli` binds flags and config. `internal/vcto` reconciles upstream records, evaluates routes and blockers, and performs guarded writes. The dashboard does not implement a second set of write rules.

- `desktop/App/FactoryDashboard.swift` holds shared state and routes between panels. Feature-specific `Dashboard*.swift` files render the panels. `DashboardCommands.swift` resolves the executable, prefers the configured checkout, supplies the dashboard ledger and records panel actions.
- `desktop/Core` provides the shared `TemperCLI` client and decodes snapshots and action results. The client adds the Linear profile and ledger only to commands that support those flags. It drains stdout and stderr concurrently so a large response cannot block the process on a full pipe.
- Control runs `temper vcto conductor --once --json`. The default terminal output remains human-readable. The version 1 JSON report includes `triage_enabled`, `triage_found` and `triage_applied` so a disabled stage is distinguishable from an empty pass. Go and Swift tests share [the report fixture](../internal/vcto/testdata/conductor-v1.json). If the dashboard cannot decode the report, it reports the error without replaying a potentially successful write.

### Reading work and changing a ticket

Sync and triage are separate commands. The first path below feeds the dashboard. The second runs in the CLI; opening a snapshot never starts a sweep.

```mermaid
sequenceDiagram
    participant Timer as Terminal or timer
    participant App as Mac dashboard
    participant CLI as Go CLI
    participant Up as GitHub and Linear
    participant Local as Local ledger and files
    App->>CLI: Sync now (repos, teams, profile, db, output)
    CLI->>Up: Read PRs and issues
    Up-->>CLI: Source observations
    CLI->>Local: Record observation and export snapshot
    Local-->>App: Load snapshot JSON
    Note over CLI,Local: A separate host uses its own files
    Timer->>CLI: vcto triage sweep
    CLI->>Up: Read Linear candidates and routing inputs
    CLI->>CLI: Check blockers and draft missing criteria if configured
    alt Preview
        CLI-->>Timer: Proposed changes and blockers
    else Apply, for each eligible issue
        CLI->>Local: Claim issue UUID and revision
        opt Claim acquired
            CLI->>Up: Re-read issue before writing
        end
        alt Claim acquired and revision still matches
            CLI->>Up: Save issue and read it back
            CLI-->>Timer: Report verification result
        else Changed or already claimed
            CLI-->>Timer: No write
        end
    end
```

Preview can send issue content to an enrichment model. Read-back detects mismatches; it does not roll back a remote write. See [triage safety](TRIAGE_SWEEP.md#write-safety) and the [user guide](USER_GUIDE.md) for operating instructions.

### GitHub watcher and PR jobs

`watch-prs` reads GitHub independently of the conductor. It compares complete,
paginated snapshots, emits JSON lines and atomically replaces a private checkpoint
with the new snapshot and proposed jobs. Only the watcher writes that file.

On Linux, `temper-pr-dispatch.path` notices checkpoint replacements and starts
`pr-dispatch --latest` in preview mode. The consumer rechecks GitHub and consults
worker health, quota, occupancy, pauses and the shared ledger. A merge routes to
a read-only Linear lookup instead of a worker. An explicitly authorized launch
reserves a stable job ID in the ledger and starts from the verified PR head.
See the [operator runbook](TRIAGE_SWEEP.md#pr-event-dispatch-optional-preview-first).

## Core boundaries

### Runtime
Owns run lifecycle, durable state, budgets, events, workflows, checkpoints and cancellation.

### Workspace manager
Creates isolated git worktrees, snapshots state, computes diffs, restores checkpoints, and exposes repository-state signals to Reflex.

### Agent adapters
Wrap execution environments such as Cursor Agents, Claude Code, Codex, OpenCode and Hermes.

### Provider adapters
Wrap inference backends such as Anthropic, OpenAI, oMLX and Ollama. Provider capabilities are negotiated rather than reduced to a lowest-common-denominator API.

### Evaluator
Produces evidence: tests, compile state, lint, acceptance criteria, diff quality, task-specific checks and optional model-based judgments.

### Arbiter
Chooses agents/models/strategies based on task features, constraints, capabilities, history and policy.

### Reflex
Determines whether execution is progressing, stalled, looping or regressing and selects recovery actions.

## Execution model

A run is a durable state machine backed by an append-only event stream.

```text
created → classified → planned → executing
                              ↘ evaluating
                              ↘ recovering
                              ↘ waiting_human
                              ↘ completed
                              ↘ failed
                              ↘ cancelled
```

A single task is not permanently bound to a single agent. A run may hand work from OpenCode to Codex, or Cursor to Hermes, while preserving workspace and run history.

## Workflow model

Workflows should eventually be DAGs:

```text
              plan
               │
        ┌──────┴──────┐
        ▼             ▼
    backend        frontend
      Codex          Cursor
        └──────┬──────┘
               ▼
             review
         OpenCode + oMLX
               │
               ▼
             repair
             Hermes
```

## Storage

| Data | Location | Purpose |
| --- | --- | --- |
| Supervised runs | `.temper/temper.db` | Inspect and resume runs from the checkout. |
| VCTO ledger | CLI default `.temper/vcto.db`; dashboard `$XDG_CONFIG_HOME/temper/vcto/vcto.db` (fallback `~/.config/temper/vcto/vcto.db`) | Cache observations and track action claims. Use an explicit `--db` to share one ledger on one host. |
| Dashboard snapshot | `dashboard-snapshot.json` beside the dashboard ledger by default | A point-in-time export. Opening another file does not change the ledger or the connected accounts. |

Keep one writer per team across hosts. Claims in separate SQLite databases cannot coordinate concurrent actions.

## Security

Agent execution can run arbitrary code. Temper should treat workspace execution as hostile by default.

Shipped controls:

- Native agent (`temper run`, `internal/agent/tools.go`): read, write, search and
  patch reject paths outside the workspace root, including through `..` and
  symlinks. Shell commands follow a configurable allow/ask/deny policy
  (`shell.policy`/`allow`/`deny`) recorded as `shell.decision` events, and
  receive only allowlisted environment variables (`shell.env_allow`). Known
  secret formats and configured `shell.secrets` values are redacted from tool
  output and evaluator artifacts before storage.
- Unattended PR workers (`internal/prsandbox`): Bubblewrap isolation on Linux
  with a read-only bind of the worktree, private tmpfs home and no network,
  used by `internal/vcto`. Container isolation is not yet applied to native
  `temper run`.
- Build adapters (Claude, Codex, Cursor): each CLI's own sandbox flag, with a
  shared environment allowlist (`internal/agent/build_env.go`).

Planned controls:
- container/sandbox execution for native `temper run`
- per-agent permissions
- network policy hooks
- audit events for external actions
