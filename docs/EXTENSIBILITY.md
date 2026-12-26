# v0.7 plan: extensibility — MCP/ACP, hooks, skills, profiles, permissions (VAL-5087)

Scoped plan against the current code. Roadmap status lives in
[ROADMAP.md](ROADMAP.md#v07--extensibility-tools-skills-and-policy-later);
this doc drafts the architecture and phased tickets without destabilizing
the existing agent/provider adapters.

## Current state

- **Providers/agents are config, not code:** `providers:` and `agents:`
  (including `type: exec` entries for any CLI) live in `temper.yaml`;
  list order is preference with fall-through on failure.
- **External agents use one seam:** the Sidecar interface (Poll + Inject);
  wired agents (Hermes, Cursor, OpenCode, Muse, Goose, Claude Code,
  Codex) are adapters behind it, not core paths.
- **Tools are a fixed set** in `internal/agent/tools.go` (shell, read,
  write, patch, search, git). There is no user-defined tool surface.
- **MCP exists in exactly one place:** the Linear client path
  (`internal/vcto/linear_mcp.go`, via `mcp-remote` subprocess with profiled
  OAuth). Agents do not consume MCP servers through Temper.
- **Permissions are partial:** `Shell.Deny` command patterns and
  provider/model allow/deny exist; there are no per-tool, path-scoped, or
  ask-flow permissions, and secret redaction is display-only.
- **Skills/hooks today are editor-side** (`.agents/skills/`, omp skills),
  not a Temper runtime API. The run event stream
  (`internal/event`) already broadcasts everything a subscriber would need,
  but nothing consumes it externally.

## Architecture principles

1. **Declarative before code.** Extensions are config data (tool grants,
   MCP server commands, instruction bundles) loaded through the existing
   config layering — never Go plugins, never arbitrary code loaded into
   the trusted binary. Anything executable runs as a supervised subprocess
   under the same sandbox rules as worker agents (`internal/prsandbox`).
2. **Profiles bundle policy, they don't fork behavior.** An agent profile
   = {provider/model binding, tool grants, instruction files, MCP servers}.
   Profiles compose with existing routing allow/deny instead of replacing
   it.
3. **Hooks observe first.** Event subscribers receive the existing event
   stream read-only. Mutation hooks (approve/modify tool calls) arrive
   only with the ask-flow permissions slice, behind explicit opt-in.
4. **The trusted-fix path stays extension-free.** `type: exec` agents are
   operator-configured on the operator's own runner; no extension
   mechanism may widen what untrusted/fork-authored work can trigger.

## Phased tickets (draft)

### 1. Per-tool and path-scoped permissions (first; no new execution surface)

Config-only rules evaluated in the agent tool layer: per-agent tool
allow/deny, path prefixes the write/patch tools may touch, and an `ask`
tier that surfaces as a pending-approval in the existing recovery UX.
Exit: a profile that denies `shell` and confines writes to `src/**` is
enforced by tests in `internal/agent`, with `doctor` reporting invalid
rules.

### 2. Generic MCP client for agent tools

Local stdio MCP servers declared in config (`mcp_servers:` per profile),
spawned and supervised like sandbox workers (bounded, killed on run end),
their tools exposed alongside built-ins under a `mcp__<server>__` prefix.
Remote servers only over HTTPS with bearer/OAuth tokens from env/profile
storage — reusing the Linear path's profile machinery. Exit: a fixture
MCP server's tool callable in a plain run; disabled by default per
profile; server crash degrades to "tool unavailable", never a hung run
(the VAL-5032 deadline discipline applies).

### 3. Skills and instruction profiles as data

Named bundles (in `temper.yaml` or a `.temper/skills/<name>/` directory)
containing instruction markdown + recommended tool grants + MCP server
refs, selectable per run/agent. No code in bundles. Exit: one bundle
shipped in `examples/` exercised by a test run; bundles from untrusted
repos are never auto-loaded (explicit path/profile reference only).

### 4. Lifecycle event subscribers (observe-only)

A config-declared subscriber command receiving run events as JSON lines
on stdin (debounced, best-effort, failures logged not fatal). This is the
hook API's v1: compaction/lifecycle notifications ride the same stream.
Exit: fixture subscriber receives `step.completed`/`run.failed` in order;
a slow subscriber cannot block the run loop beyond a bounded flush window.

### 5. ACP (defer until demanded)

ACP support is justified only by a concrete external agent that speaks
nothing else. The Sidecar seam already covers today's wired agents.
Revisit when a named agent requires it; do not build speculatively.

### 6. Extension manifests/versioning (defer)

Versioned manifests and a discovery catalog pay off only with multiple
real third-party extensions. Until slices 1–4 have users, config schema
versioning (already the policy files' de-facto mechanism) is enough.

## Security requirements

- Extensions inherit the *weakest* sandbox of their context: sandboxed
  workers get sandboxed extensions; nothing runs from a skill/MCP config
  in the unsandboxed trusted-fix path unless the operator's own config
  declares it.
- MCP servers and subscriber commands are operator-declared executables —
  `doctor` lists every executable a config can launch, so a stray config
  entry is auditable.
- Secret handling: env filtering for subprocess extensions (allowlist per
  server), and event redaction extended from config-display to subscriber
  payloads before slice 4 ships.
- Skills/MCP content from a cloned repo is untrusted input: never
  auto-discovered from checkout-local files without an operator-set
  profile reference.

## Non-goals

- No in-process plugin loading (Go `plugin` or otherwise).
- No marketplace/catalog before there are extensions to catalog.
- No permission tier that silently widens today's defaults: every new
  grant is opt-in per profile.
