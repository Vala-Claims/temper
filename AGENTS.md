# Temper Agent Guide

This file provides guidance for LLMs and human contributors working on the Temper repository.

## Repository workflows

- For a requested commit, push and PR, follow the checked-in [CPR skill](.agents/skills/cpr/SKILL.md), including from Cursor. The [Cursor signing rule](.cursor/rules/git-signing.mdc) uses the policy below.
- For CLI or dashboard work, start with the [user guide](docs/USER_GUIDE.md) and [architecture diagrams](docs/ARCHITECTURE.md#high-level-system). Keep workflow decisions in Go and test the data consumed by Swift.
- For VCTO changes, read the [rollout guide](docs/VCTO_ROLLOUT.md) and, for headless routing, the [triage sweep guide](docs/TRIAGE_SWEEP.md). Use fixtures or preview commands for verification, not live writes.
- For a macOS release, follow the [dashboard release guide](docs/DASHBOARD_RELEASE.md). Dashboard and CLI tags are separate.
- For a CLI release, follow the [release guide](docs/RELEASING.md). The release workflow needs no credential beyond its own `GITHUB_TOKEN`.

## Current state of PR automation

Read this before touching `temper vcto pr-*`. Update it in the same PR as any change to what it describes. Host names, account details and quotas do not belong here (this repository is public); keep them in private operations notes.

**What runs today**

| Stage | Behavior | Limits |
| --- | --- | --- |
| Watch | `vcto watch-prs` records PR changes as jobs | |
| Linear handoff | Dispatch checks the configured owner or pins the current issue assignee | Requires an assigned issue in the configured team |
| Review, classify, investigate | Sandboxed worker writes a report | OMP on a `spark/` model only |
| `remediate`, `conflict` | Sandboxed worker edits a local worktree | No shell, no tests, **never commits or pushes**. A run that changes nothing fails |
| Comment fix | `vcto pr-comment-fix` can push a verified fix and resolve the thread | Only for allowlisted comment authors |
| Trusted fix | `vcto pr-fix` runs a configured agent on a change request, checks it and pushes it | Trusted authors only; **not sandboxed** |
| Merge | `vcto pr-merge` merges PRs that pass the gates | Waits while a base-branch deploy runs; never merges a PR with an agent-fix commit |

A failed sandbox run, and every trusted-fix run, leaves its output in `.temper/pr-logs/`.

**Trusted fix rules (do not weaken without the maintainer's say)**

- Agents are `type: exec` entries in `temper.yaml`; order, authors, reviewers, checks and protected branches come from the policy. Nothing host-specific is hardcoded.
- List order is preference. A failing agent (including one out of credits) falls through, so a self-hosted model goes last.
- Push to the PR branch only, never force, never a default, base or protected branch.
- A PR with a `Temper-Agent-Fix:` commit is merged by a person.

**Known gaps**

- The sandboxed `remediate` and `conflict` routes still use OMP and Spark only and never push. `pr-fix` does not handle merge conflicts.
- The sandboxed queue has one shared slot, so reviews can queue for hours. A run that dies without a verified outcome holds that slot only until its lease expires; the next apply pass reclaims it automatically.
- Trusted fix does not read remaining quota; it finds out by running the agent.

**Where configuration lives**

- `temper.yaml`: `agents:` (including `type: exec` for any CLI) and `providers:`. See `examples/temper.yaml`.
- `workers.json`: which workers exist, their roles, capacity and quota key.
- PR review and merge policy files: routes, trusted authors, models and concurrency. See [the triage sweep guide](docs/TRIAGE_SWEEP.md).

## Git signing and authorization

- Editing files does not authorize committing, pushing, opening a PR, tagging or merging. Stay within the requested workflow. `/cpr` authorizes a commit, push and PR, **not a merge**. Merge only with explicit authorization and required checks and reviews satisfied.
- The maintainer has a standing instruction for agents working on their behalf: for Temper code changes, open a PR, merge it once CI passes on that head, then update the maintainer's runner. It does not cover releases, tags or other repositories, and does not apply to other contributors' sessions.
- Use the contributor’s existing Git identity and signing settings for commits and tags. Signing is optional; no GPG key is needed. If configured signing fails, report the error rather than disabling it or changing Git configuration.

## Project Overview

Temper is a source-available adaptive control plane for coding agents. It supervises agents (like Cursor, Claude Code, Codex, OpenCode, Muse Code) by measuring progress, detecting stalls/loops, changing strategy, and verifying outcomes. It sits above the agents, not as another monolithic agent.

Key components:
- **Agent**: Native Go agent with shell, read, write, patch, search, git tools.
- **Reflex Judge**: Heuristics-based progress evaluator; invokes a local SLM (default: oamazonasgabriel/lfm2.5-2.6b:q4_k_m-8gbGPU) only when uncertain.
- **Event Model**: SQLite-backed event store for run history.
- **TUI**: Charmbracelet-based terminal interface (alt screen) with `--plain` mode for CI.
- **CLI**: `temper` (TUI), `temper run` (supervised run), `temper inspect`, `temper config`, etc.

## Development Setup

### Prerequisites
- Go 1.27.5+
- Optional: Ollama (for reflex judge), or configure other providers via API keys.

### Building
```bash
go build -o temper ./cmd/temper
```

### Running Tests
```bash
go test ./...
go vet ./...
# On macOS, for the dashboard core:
swift test --package-path desktop/Core
```

For SwiftUI changes, also [build the native app](README.md#native-macos-dashboard).

### Running the TUI
```bash
temper
# or
temper run "your goal here"
```

### Configuring Providers
Temper probes providers in this order:
1. Ollama Cloud (if `OLLAMA_API_KEY` set)
2. Local Ollama (`:11434`)
3. OpenAI-compatible (if `OPENAI_API_KEY` set)
4. Anthropic (if `ANTHROPIC_API_KEY` set)
5. Gemini (if `GEMINI_API_KEY` set)

Config files (later wins):
- Defaults
- `$XDG_CONFIG_HOME/temper/temper.yaml` or `~/.config/temper/temper.yaml`
- `~/.temper.yaml`
- `./temper.yaml` or `./.temper/config.yaml`
- Environment variables (`TEMPER_*`, provider API keys)
- CLI flags (`--plain --config --agent --provider --model`)

See `examples/temper.yaml` for an example.

## Coding Conventions

### Go
- Follow [Effective Go](https://golang.org/doc/effective_go.html) and Go [code review comments](https://github.com/golang/go/wiki/CodeReviewComments).
- Use `golangci-lint` for linting (config in `.golangci.yml` if present).
- Tests: table-driven where appropriate; keep test files next to implementation (`*_test.go`).
- Error handling: wrap errors with `%w` or use `errors.Is`/`errors.As` for sentinel errors.
- Logging: use `slog` (standard library) with structured attributes.

### Naming
- Packages: lowercase, single word, no underscores.
- Interfaces: suffix `-er` when appropriate (e.g., `Provider`, `Store`).
- Structs: `PascalCase`.
- Methods: `camelCase`.

### Imports
- Group: standard library, external, internal.
- Use `goimports` format.

### Documentation
- Exporting functions/types: must have godoc comments.
- Package comments: file-level comment at top of `doc.go` or one `.go` file per package.

## Testing
- Unit tests: `go test ./...`.
- Integration tests: none currently; avoid heavy external dependencies in unit tests.
- Mocking: use interfaces for dependency injection; consider `gomock` or manual fakes if needed.

## Releasing
- The project uses Git tags for releases (e.g., `v0.1.0`).
- Release process:
  1. Ensure `main` is up to date and tests pass.
  2. Check `Version` in `internal/cli/cli.go` against the planned CLI release.
  3. Tag the approved commit with `git tag -a vX.Y.Z -m "Release vX.Y.Z"`.
  4. When authorized, `git push origin vX.Y.Z` triggers [the CLI release workflow](.github/workflows/release.yml).
- No Homebrew formula. Users install with `install.sh` or `go install`.

## LLMs and Agents
Temper is designed to supervise coding agents. When extending Temper:
- Consider the reflex judge loop: Goal → Plan → Action → Observation → Progress evaluator → (progressing|uncertain|stalled|looping|regressing|complete).
- The reflex judge is pluggable; defaults to heuristics + optional SLM.
- Tool implementations live in `internal/agent/tools.go` (shell, read, write, patch, search, git).
- External agents use the Sidecar interface (Poll + Inject). Wired: Hermes, Cursor, OpenCode, Muse, Goose, Claude Code, Codex. Continuity: `temper continue <run-id>`, prompt queue while busy, `switch_agent` handoff.

## Directory Structure
```
.
├── cmd/                    # Main applications (temper CLI)
├── desktop/                # SwiftUI app and TemperCore package
├── dist/                   # Built binaries (if checked in)
├── docs/                   # Markdown documentation (ARCHITECTURE.md, REFLEX.md, etc.)
├── examples/               # Example config files
├── internal/
│   ├── agent/              # Agent core, tools, known agents
│   ├── arbiter/            # Decision making based on reflex assessments
│   ├── artifact/           # Artifact storage (files, outputs)
│   ├── cli/                # Command routing and flags
│   ├── config/             # Configuration loading and persistence
│   ├── debuglog/           # Structured logging
│   ├── evaluator/          # Reflex judge implementation
│   ├── event/              # Event model and storage
│   ├── provider/           # LLM provider abstraction
│   ├── run/                # Run orchestration (goal, plan, action, observation)
│   ├── store/              # SQLite event store
│   ├── term/               # Terminal abstraction
│   ├── tui/                # Terminal UI (Charmbracelet)
│   ├── vcto/               # Reconciliation, routing, ledger and actions
│   └── workspace/          # Worktree and workspace management
├── site/                   # Astro-based website (temper.baby)
└── go.mod, go.sum
```

## Getting Help
- Check `docs/` for detailed design documents.
- File issues on GitHub for bugs or feature requests.
- For contribution questions, open a discussion or contact maintainers.