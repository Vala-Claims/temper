# Project Plan

> **Not the source of truth.** `ROADMAP.md` is Temper's authoritative plan; this file is a thin pointer plus the durable thesis and scope notes. Phase → roadmap map:
>
> | Phase | Maps to | Status |
> |---|---|---|
> | Phase 0 — Foundation | v0.1 | done |
> | Phase 1 — Native supervised loop | v0.1 | done |
> | Phase 2 — Meta-harness | v0.2 | done (Aider later) |
> | Phase 3 — Arbiter | v0.5 core | done (policies, chains, accounting; classifier partial) |
> | Phase 4 — Reflex maturity | v0.4 | done (semantic stagnation, full compaction later) |
> | Phase 5 — Learning | v0.12 | later (telemetry schema only) |
> | Phase 6 — VCTO factory + desktop console | v0.6 | done (shipped ahead of plan; see ROADMAP v0.6) |
>
> The original engineering backlog (event envelope, SQLite store, worktree manager, provider/agent interfaces, OpenAI/oMLX/Ollama providers, exec adapter, Reflex detectors, evaluator, Arbiter policies, run inspection) is fully built; see `ROADMAP.md` for per-item evidence. The VCTO software-factory layer and native macOS console shipped beyond the initial backlog and are recorded in ROADMAP v0.6.

## Product thesis

Temper is the control plane for coding agents: route, supervise, recover and improve execution across Cursor, Claude Code, Codex, OpenCode, Hermes and other agents, using cloud or local models including oMLX and Ollama.

## Scope discipline

Do not initially build:

- an IDE
- autocomplete
- GitHub replacement
- project management
- a generic RAG platform
- a vector database
- a custom model
- a large hosted control plane

### What VCTO is, under this rule (reconciled)

VCTO (ROADMAP v0.6) supervises **factories of coding agents**: it observes enrolled
GitHub and Linear scopes, dispatches gate-checked builds to quota-aware workers, and
drives the guarded chain (triage → dispatch → publish → handoff → review → merge →
acceptance → closure) where **every write is operator-confirmed, revision-guarded, and
verified by read-back into a shared audit ledger**. It is not project management:
Linear and GitHub stay the systems of record for issues and code, existing automation
keeps its role during observation, and Temper adds supervision, verification, and an
auditable trail on top. The native macOS console observes and steers those same guarded
paths — it is another operator surface, never a bypass around the CLI gates.

The wedge is **progress-aware supervision and recovery across agents** — VCTO extends it from single runs to whole factories.
