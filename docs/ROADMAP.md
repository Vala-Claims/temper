# Roadmap

> Historical PR numbers below refer to development before the public repository was created.

> **Source of truth.** This file is Temper's authoritative plan. `PROJECT_PLAN.md` is a thin pointer into it (see that file). Statuses: `[done]` shipped, `[partial]` substantively started, `[next]` queued near-term follow-up, `[later]` not started. Evidence in parentheses.

Temper's roadmap is intentionally layered: first prove **progress-aware supervision and recovery**, then expand into the surrounding control-plane features needed to run coding agents reliably across local, remote, interactive, and automated environments.

The goal is not to become an IDE. The goal is to become the runtime that can sit underneath a CLI, TUI, editor, desktop app, CI job, remote worker, or automation trigger.

---

## v0.1 — Runtime foundation [done]

Core execution primitives:

- Go CLI [done] (`cmd/temper`)
- configuration loader and schema [done] (`internal/config`)
- append-only event store [done] (`internal/store`, SQLite)
- run state machine [done] (`internal/run` transitions)
- run inspection [done] (`temper inspect <run-id>`)
- git workspace abstraction [done] (`internal/workspace`)
- checkpoints and rollback [done] (`Checkpoint`/`Rollback`)
- native agent loop [done] (`drive`)
- shell / read / write / patch / search / git tools [done] (`internal/agent/tools.go`)
- test and compile evaluator interface [done] (`internal/evaluator`)
- structured logs and telemetry [done] (`internal/debuglog`, events)
- cancellation and timeouts [done]
- artifact storage [done] (`internal/artifact`)

Providers:

- oMLX [done] (`omlx` registry type)
- Ollama [done]
- OpenAI-compatible endpoints [done] (`openai` type + URL)
- OpenAI [done]
- Anthropic [done]
- Gemini [done]
- OpenCode Zen [opt-in] (explicit provider config only; not a shipped default — removed from built-in defaults, use Ollama Cloud instead)

Reflex baseline:

- repeated-action detector [done]
- repeated-error fingerprint detector [done]
- basic recovery ladder [done]

**Exit criterion:** Temper can execute and inspect a coding task, detect a simple loop, intervene, and verify the outcome. [done] (mock prompt-delivery check: `TestReflexPromptDelivery`; real-model uplift not yet measured — opt-in harness: `internal/run/uplift_bench_test.go`, `TEMPER_UPLIFT_BENCH=1`)

---

## v0.2 — Meta-harness and session continuity [done]

First-class external agent adapters:

- OpenCode [done] (`internal/agent/opencode.go`)
- Claude Code [done] (`claude_code.go`)
- Codex [done] (`codex.go`)
- Cursor Agents [done] (`cursor.go`)
- Hermes Agent [done] (`hermes.go`)
- Muse Code [done] (`muse.go`)
- Goose [done] (`goose.go`)
- generic `exec` adapter [done] (`exec.go`)
- Aider adapters [later] (P1 candidate, no code)

Agent runtime capabilities:

- capability negotiation [partial] (`Capabilities` advertised and honored; no handshake protocol)
- model/provider override when supported [done] (`ModelOverride`)
- start / stop / interrupt [done] (`Start`/`Interrupt`; stop via interrupt + cancel)
- resumable sessions [done] (`Resume`/`Bind`)
- persistent conversation/session IDs [done]
- agent status and lifecycle events [done] (`AgentStarted`/`SidecarBound`/`AgentSwitched`)
- session recovery after Temper restart [done] (`temper continue <run-id>`)
- prompt queuing while an agent is active [done] (follow-up input)
- durable prompt drafts / pending input [done] (queue rebuilt from `prompt.queued`/`prompt.delivered` on continue, `prompt.draft` journals the typed-but-unsent input; TUI status shows the queue and restores the draft, work panel shows the pending count)
- attachments and file references [later] (no code)
- plan / build / debug / custom execution modes [later] (no code)
- subagent event capture [later] (capability flag only, not driven)
- clean handoff from one agent to another [done] (`switch_agent` recovery rung)

**Exit criterion:** one task can start in one agent, survive a restart, and be recovered or continued by another agent without losing workspace or execution history. [done]

---

## v0.3 — Workspace and git lifecycle [done]

Workspace management:

- isolated git worktrees [done] (`PrepareBranch`)
- existing-workspace mode [done] (`Attach`)
- configurable worktree directories [later] (fixed at `.temper/worktrees`)
- base-branch / branch-strategy policies [done] (`branch_prefix`, `base_branch`)
- task archive / restore / delete [done] (v0.4 lifecycle commands)
- deterministic teardown and orphan-process cleanup [partial] (worktree removal yes; orphan processes no)
- disk-usage accounting and worktree cleanup [done] (`DiskUsage`/`Orphans`)
- workspace lifecycle scripts [later] (no code)
- project-level environment variables [later] (no code)
- project / task configuration layering [done] (files + env + flags)
- file watching and repository invalidation [later] (no code)
- content search across workspace files [done] (search tool)
- symlink/path handling [done]
- empty-repository bootstrap [later] (worktree setup assumes existing history)

Git / forge lifecycle (`internal/forge`, GitHub via `gh` only):

- branch creation and publishing [done] (`Publish`)
- fork workflows [later] (attempt-branches are not repo forks)
- commit creation and history [done] (checkpoints; history via git)
- automatic pull-request detection [done] (`Forge.Find`)
- create draft / regular pull requests [done] (`CreateOptions.Draft`)
- synchronize PR state [done] (`Forge.Sync`)
- mark ready / close / merge [done] (`Forge.Ready`/`Close`/`Merge` + `temper pr ready`/`close`/`merge`; merge pins the expected head and confirms by read-back)
- base-branch resolution [done] (`ResolveBase`)
- changed-file and commit views [later] (no code)
- CI/check status ingestion [done] (`Forge.Checks`)
- review comments and line comments [done] (`Forge.Comments` flattens reviews with file:line anchors, `Comment` posts, `Review` submits approve/comment/request-changes; CLI list/post via `temper pr comment`)
- per-commit review data [later] (no code)
- multiple forge identities/accounts [later] (single `gh` auth)
- enterprise/self-hosted forge support [partial] (via `gh` host config, untested)

**Exit criterion:** a Temper task has a complete, recoverable lifecycle from workspace creation through verified pull request. [done] (workspace → branch → PR → ready → checks → comment/review → merge verified by read-back)

---

## v0.4 — Reflex: progress intelligence [done]

Advanced observable-progress detection:

- cyclic tool/action sequences [done] (`repeated-cycle`)
- repeated error fingerprints [done] (`repeated-error`)
- repository-state stagnation [done] (`repo-stagnation`)
- test-score stagnation [done] (`test-stagnation`)
- compiler/linter stagnation [done] (same fail-fingerprint detector covers both)
- regression detection [done] (`evaluator-regression`, `edit-oscillation`)
- token/cost burn without progress [done] (`token-burn`, `cost-burn`)
- planning-without-execution detection [done] (`plan-without-exec`)
- file edit/revert oscillation [done] (`edit-oscillation`)
- semantic stagnation [later] (needs embeddings/LLM judge depth)
- configurable per-project detectors [done] (`ReflexDetectors`)
- detector confidence and evidence trails [done] (`Score` + `Evidence`)

Recovery actions:

- goal re-anchoring [done] (`recoveryPrompt`)
- replan [done] (family-conditioned via `PreferRecovery`)
- context compaction / failed-attempt summary [done] (`SummarizeAttempts` + `AttemptSummary.Render`, attached to every recovery injection; `reflex.recovery_summary` toggles it)
- critic/debugger invocation [done] (preferred for repeated-error / regression)
- model switch [done] (native real escalate; sidecar ModelOverride inject)
- provider switch [done] (via model escalate fallback)
- agent switch [done] (v0.2 handoff)
- checkpoint rollback [done]
- alternate-approach fork [done] (`ForkAttempt`)
- human escalation [done] (preferred for `discover:*`)
- intervention attempt limits / backoff [done] (`LadderConfig`)

Remaining: semantic stagnation.

---

## v0.5 — Arbiter: adaptive routing [partial]

Routing inputs:

- task/repository classification [partial] (follow-up classifier only)
- language/framework detection [done] (`arbiter.DetectLanguages`, manifest-marker classification; `Decision.Languages`)
- agent capabilities [done] (`agent.Capabilities`)
- provider/model capabilities [done] (static `provider.Capabilities`)
- context requirements [later] (no code)
- privacy constraints [partial] (`local_first` is the proxy; no constraint model)
- cost budgets [done] (`MaxCostPerTask`)
- latency targets [later] (no code)
- provider health [done] (`Discover` liveness)
- local resource availability [later] (no code)
- previous attempts [done] (`tried` set)
- historical success [later] (v0.12 work)

Routing features:

- deterministic policy rules [done]
- hard allow/deny constraints [done]
- local-first execution [done] (enforced)
- fallback and escalation chains [done] (`NextInChain`)
- planner / implementer / reviewer role assignment [later] (no code)
- model effort/reasoning controls [later] (no code)
- cost/token/latency accounting [done] (`Ledger`)
- candidate scoring and explainable routing rationale [done] (`scoredCandidates`: best/local-first/key/live integer scores, descending; rationale narrated, emitted, and shown in TUI)
- provider health checks [done] (discovery probes)
- model catalog and capability discovery [done] (`provider.Catalog` merges per-provider `Models()`; `temper config models`)

---

## v0.6 — VCTO: multi-repository software factory [done]

Shipped ahead of plan (the runtime shipped first; the factory layer landed in the
unreleased v0.6.0 work). This is Temper supervising **factories of agents**, not project
management: every write drives preview → confirm → expected-revision → ledger-claimed →
read-back-verified CLI paths, and the audit trail lives in the shared SQLite ledger.

Work-source and coordination layer (`internal/vcto`, `temper vcto …`):

- Linear MCP OAuth read/write bridge [done] (`linear_mcp.go`, official mcp.linear.app, profiled tokens; headless hosts get the paste-the-code flow via `isHeadless()`)
- offline snapshot contract [done] (`vcto snapshot` fixture mode, PR #19/#27)
- read-only reconciliation [done] (`vcto sync`, PR #28; `--cached` re-render, PR #45)
- configurable default repository [done] (`vcto target` precedence chain, PR #38)
- snapshot history in the ledger [done] (`--history` fact rows, PR #87)
- issue list and candidate linking [done] (`vcto issues`, `candidate_links`)
- Linear triage preview/apply [done] (PR #21/#29, revision-guarded)
- assign controls with blocker gates [done] (PR #37/#94)
- quota-aware worker dispatch [done] (PR #22/#32–#34, Codex/Claude/Cursor/Muse/native)
- dispatch reservation ledger + resolve [done] (PR #58; `--db` registration fix)
- live IDE/sidecar occupancy probing [done] (`vcto workers probe`, PR #46)
- publish completed runs as GitHub PRs [done] (PR #36)
- handoff linking with chain-order enforcement [done] (PR #96; handoff-before-merge hard constraint)
- independent review controls + protected merge [done] (PR #35/#93)
- Slack review reminders, deduped per head [done] (PR #25/#35)
- journal-audited admin override [done] (PR #97)
- acceptance evidence bundles + observers [done] (PR #26/#42–#44/#48)
- evidence-backed Linear closure [done] (PR #39/#67)
- factory pause, gate-honored and durable [done] (PR #90/#91)
- read-only status chat [done] (`temper vcto ask`, ledger byte-equality asserted, PR #98)
- connectors: Slack OAuth + rollup [done] (PR #52/#60; Keychain store, localhost callback)
- advisory decider layer [done] (Strands Decider choice/noul over eligible options; absent-on-failure, never gates — PR #75–#78)
- Cursor add-on meter-class gate [done] (PR #69)

Desktop operator console (`desktop/`, native macOS, signed + notarized):

- snapshot dashboard with auto-refresh [done] (PR #27/#41)
- settings pane: workspace paths, Slack channel/reviewer, override reason [done] (PR #101)
- connectors sheet: Slack status + decider row [done] (PR #53/#101)
- timeline charts from ledger history [done] (burndown, new-tickets sparkline, PR #89)
- work panel: claims, runs, resolve [done] (PR #92)
- dispatch preview/launch surface [done] (PR #104)
- review gate/remind/merge + schedule pass [done] (PR #105)
- acceptance bundle check and close [done] (PR #106)
- assign → publish → handoff chain without typing ids [done] (PR #102/#107)
- in-app sync replacing file-open flow [done] (PR #103)
- triage preview/apply for a Linear issue [done] (PR #102)
- signed/notarized DMG release pipeline [done] (PR #50, `dashboard-v*` tags)

Dispositions (see `docs/VCTO_ROLLOUT.md` → "Deferred items: dispositions"): cycle-scoped
burndown **shipped** (`SnapshotFact.Cycle` + desktop cycle picker); decider live
calibration **kept**, operator-run `strands-decider serve`, bands documented as uncalibrated
until measured; assign-preview harness suggestion **dropped** (display-only preview shape;
`temper vcto dispatch` covers it).

---

## v0.7 — Extensibility, tools, skills, and policy [later]

Protocols and extension points (all [later]; `MCP`/`ACP` exist only as capability flags):

- MCP local servers
- MCP remote servers
- MCP authentication/OAuth
- per-agent MCP enablement
- ACP support where useful
- custom tools
- reusable skills
- reusable agent profiles / roles
- reusable rules/instructions
- reusable commands/prompts
- plugin/hook API (note: orca agent hooks are external to Temper, not a Temper API)
- lifecycle hooks
- compaction hooks
- event subscribers
- extension discovery/catalog
- versioned extension manifests

Permissions and policy:

- allow / ask / deny rules [partial] (shell deny patterns; no ask flow)
- path-scoped file permissions [later]
- command-pattern shell permissions [done] (`Shell.Deny`)
- external-directory controls [later]
- network controls [later]
- provider/model allow/deny policy [done]
- per-agent permissions [partial] (routing allow/deny; no tool-scoped per-agent perms)
- per-tool permissions [later]
- explicit auto-approval mode [partial] (`ReflexAuto` covers recovery)
- secrets/environment filtering [later]
- secret redaction in events/logs [partial] (`temper config` display only)
- human approval boundaries [partial] (recovery approvals; no tool approvals)

**Exit criterion:** a third party can add an agent, provider, tool, skill, hook, or policy without modifying Temper core. [later]

---

## v0.8 — Remote and multi-machine execution [later]

Remote workspace support (all [later], no code):

- SSH workers
- Tailscale-friendly SSH support
- remote workspace server/daemon
- local and remote workspaces through the same API
- reconnect after sleep/network interruption
- resumable remote agent sessions
- remote file search / file watching
- remote terminals
- port forwarding for dev servers
- remote preview forwarding
- per-machine environment configuration
- per-machine available agents/providers/models
- per-machine MCP/skills inventory
- CPU/RAM/GPU/disk/resource telemetry
- remote process supervision and cleanup

Execution environments (all [later], no code):

- container/sandbox runner
- isolated VM/cloud runner interface
- environment build/bootstrap scripts
- cached/warm development environments
- last-known-good environment snapshots
- dependency/bootstrap caching
- local / SSH / container / cloud execution targets
- Linux/macOS/Windows path and shell abstraction
- ARM64/x64 support

Proof artifacts:

- command/test logs [partial] (evaluator output stored as artifacts)
- screenshots [later]
- browser artifacts [later]
- videos where supported [later]
- structured completion evidence [later]

**Exit criterion:** a run can move between local and remote execution targets while preserving the same Temper task/event model. [later]

---

## v0.9 — Automations and external work sources [partial]

VCTO (v0.6) shipped the first work-source integration and guarded automation chain —
Linear triage through acceptance closure over enrolled repositories, with quota-aware
worker dispatch and an auditable ledger. The generic interface and remaining sources are
what is left:

Automations:

- event-triggered factory cycle [done] (operator-driven guarded chain; see v0.6)
- scheduled recurring runs [done] (`temper vcto conductor --interval`, headless factory loop)
- run history [done] (ledger runs + snapshot history fact rows, v0.6)
- rerun [partial] (dispatch launch replays from a stored job)
- templates [later] (no code)
- configurable branch/base strategy [done] (`branch_prefix`, `base_branch`, v0.3)
- optional auto-approval policy [later] (every VCTO write is operator-confirmed)
- concurrency controls [done] (dispatch reservation ledger, one worker per claim, v0.6)
- budgets per automation [partial] (per-task cost cap; not per-automation)
- convert automation run into interactive task [later] (no code)
- notifications on success/failure/intervention [partial] (Slack review requests; no run notifications)

Work-source integrations:

- Linear [done] (VCTO, official MCP, profiled OAuth, v0.6)
- GitHub pull requests as publish target [done] (VCTO publish/review/merge, v0.6)
- GitHub Issues / GitLab issues / merge requests [later] (no code)
- Jira [later] (no code)
- generic webhook ingestion [later] (no code)
- generic issue/task adapter interface [done] (`vcto.PRSource`/`vcto.IssueSource`; GitHubPR and LinearIssues implement them)
- context templates per integration/project [later] (no code)
- branch naming derived from external work items [done] (VCTO dispatch branches, v0.6)
- attachments and remote documents as task context [later] (no code)
- pluggable additional trackers/document systems [later] (no code)

**Exit criterion:** Temper can accept a task from an external system, schedule or trigger execution, create an isolated workspace, run an agent, verify it, and publish the resulting change. [partial] (the chain exists for Linear via VCTO; scheduling, the generic interface, and additional sources remain)

---

## v0.10 — Operator control surface [partial]

The control surface is for **observing and steering the runtime**, not replacing a developer's editor. The native macOS console (v0.6) is the first real client of this surface for factory operations.

CLI/TUI:
- onboarding commands [done] (`temper doctor` JSON readiness report: providers/connectors/ledger/gh + `fixes` with exit 1; `temper init` scaffolds `Defaults()` YAML and prints the resolved selection with best-provider fallback)

- project/task/session browser [partial] (session picker; no task browser)
- multiple conversations per task [partial] (sessions pane)
- agent/model/mode switchers [partial] (agent + model switching; no mode switcher)
- run timeline [partial] (TUI event log pane; desktop timeline charts for factory history, v0.6)
- Reflex intervention display [done]
- Arbiter decision display [done] (`routing` line)
- prompt queue [done] (follow-up input while running)
- command palette [partial] (prefix menu)
- prompt library [later]
- reusable task templates [later]
- notifications [later]
- resource monitor [partial] (tokens/budget footer)
- searchable logs [partial] (scroll; no search)

Factory console (native macOS app, shipped v0.6 — see the v0.6 section for per-panel evidence):

- snapshot watching + auto-refresh [done]
- work panel, dispatch, review, schedule, acceptance, assign surfaces [done]
- settings pane and connectors sheet [done]
- read-only Ask pane [done]

Code/workspace inspection:

- file tree [later]
- content search [later] (agent tool only, no TUI view)
- git status [later]
- diff viewer [later]
- commit list [later]
- PR/check summaries [partial] (CLI `pr status`; run timeline renders PR event headlines + review bodies; desktop PR panel shows checks; still no live TUI summary pane)
- terminal sessions [later]
- persistent terminal scrollback [later]
- side-by-side/split views where useful [partial] (log/io/sessions panes)

Preview/testing (all [later], no code):

- dev-server detection
- local/remote port previews
- browser preview surface
- screenshot capture
- authenticated preview profiles
- UI annotation/target feedback as a later enhancement

Optional clients:

- native macOS desktop client [done] (v0.6 console, signed + notarized)
- local web UI [later]
- Tauri + Svelte desktop client [later] (superseded by the native client unless cross-platform is wanted)
- editor extensions through protocol/API integration [later]

**Exit criterion:** an operator can understand what every active agent is doing, inspect evidence, steer execution, and intervene without reading raw logs. [partial] (factory operations covered by the console; interactive single-run evidence inspection still mostly CLI/raw)

---

## v0.11 — Evaluation, parallelism, and tournaments [later]

- parallel worktrees [later]
- parallel sub-tasks [later]
- workflow DAGs [later]
- planner / implementer / reviewer workflows [later]
- multiple candidate solutions [later]
- automated test/evaluator execution [done] (evaluator runs every step)
- LLM critic/judge as supplemental evidence [partial] (critic rung + SLM judge; not tournament-scoped)
- diff complexity scoring [later]
- candidate comparison [later]
- winning-solution selection [later]
- merge/rebase of parallel work [later]
- comparative agent/model analytics [later]
- benchmark packs [partial] (single reflex uplift benchmark)
- replay against historical tasks [later]

**Exit criterion:** Temper can execute multiple strategies for the same task and select a verified winner using explicit evaluation criteria. [later]

---

## v0.12 — Learn [later]

- policy version history [later]
- run/outcome dataset [partial] (`RunTelemetry` schema only; no collection)
- strategy performance statistics [later]
- model/agent success priors [later]
- cost-normalized success metrics [later]
- local-vs-cloud escalation learning [later]
- Reflex threshold optimization [later]
- recovery-order optimization [later]
- workflow-combination scoring [later]
- offline historical replay [later]
- held-out benchmark evaluation [later]
- candidate policy generation [later]
- automatic recommendations [later]
- canary/opt-in policy rollout [later]
- rollback of policy versions [later]
- safe policy promotion [later]
- exploration budget / contextual-bandit experiments when data justifies them [later]

**Exit criterion:** historical data produces a policy change that improves held-out task performance without violating cost, privacy, or permission constraints. [later]

---

## v1.0 — Reliable agent control plane [later]

Stability and team-readiness:

- stable public plugin/adapter APIs [later]
- migration/versioning strategy [later]
- robust restart/crash recovery [partial] (`temper continue`; no crash recovery)
- distributed run locking [later]
- idempotent side effects [later]
- budgets and quotas [partial] (per-task cost cap only)
- audit trail [partial] (per-run event store; shared VCTO ledger for factory operations, v0.6; no org-level trail)
- RBAC [later]
- shared organization policies [later]
- team agent/provider catalogs [later]
- shared skills/rules/templates [later]
- organization-wide routing policy [later]
- organization-level telemetry [later]
- cross-repository learning with privacy controls [later]
- hosted control-plane option [later]
- self-hosted server deployment [later]
- enterprise SSO/secrets integration [later]

## Cross-cutting requirements

These apply throughout the roadmap rather than belonging to one release:

- resumability over restart/reconnect [partial] (`continue`; no reconnect layer)
- clear capability discovery rather than hard-coded assumptions [partial] (some id-based locality remains)
- local-first support [done]
- observable state transitions [done] (transition events)
- event-backed auditability [done] (SQLite event store)
- safe cancellation and process cleanup [done]
- cross-platform path/process handling [partial] (Go builds; Unix-centric paths)
- configuration migration [later]
- resource accounting [done] (ledger + disk usage)
- explicit permissions [partial] (routing + shell deny; rest later)
- human override at every autonomous layer [done] (human reflex mode + approvals)
- no dependence on hidden model reasoning for progress detection [done] (heuristics-first judge)

## Product boundary

Temper should **integrate with** editors, terminals, browsers, issue trackers, forges, model providers and coding agents rather than attempting to replace all of them.

The differentiating center remains:

> **Observe execution, determine whether useful progress is happening, choose the best available strategy, recover when it is not, and improve those decisions from evidence over time.**