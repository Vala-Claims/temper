# deploy/container — lightweight local temper (OrbStack / Docker)

A minimal, disposable way to run temper on your own machine when the
usual hosts are unavailable: one static binary in a small Alpine image,
tight resource limits, and bind-mounted workspace + config so nothing
stateful lives only inside the container.

## Scope (v1, honest limits)

- **Native agent + bundled OpenCode.** The image bundles temper's built-in
  agent (shell/read/write/patch/search/git tools) and the OpenCode CLI
  (musl build, pinned via `OPENCODE_VERSION` in the Dockerfile), so
  temper's existing opencode agent (`--agent opencode`) runs in-container.
  Other external CLIs (omp, Claude Code, Codex, ...) are not installed —
  dispatches that need them stay on hosts that have them.
- **OpenCode models come from `.env` keys.** OpenCode reads provider env
  keys itself — e.g. `OLLAMA_API_KEY` activates its ollama-cloud provider
  (`--model ollama-cloud/<model>`), likewise `ANTHROPIC_API_KEY` /
  `OPENCODE_API_KEY`. Note: OpenCode Zen is a separate OpenAI-compatible
  gateway (not the OpenCode CLI) and is not a shipped temper provider —
  Ollama Cloud is the default cloud path.
- **Headless agents:** `temper run --agent opencode` uses the interactive
  sidecar attach (it expects a human terminal running opencode) — in this
  container use `opencode run` directly (quickstart above) or the native
  agent. Dispatch workers on a configured host use the non-interactive
  build path (`opencode run --auto`).
- **Providers:** host Ollama on the Mac (via `host.docker.internal`) or a
  cloud API key from `.env`. No key is required to start the container.
  Host Ollama must have the built-in default model (`llama3.2`) pulled, or
  set `providers.ollama.default_model` in `config/temper.yaml` to a model
  you have.
- **VCTO reads work locally** (e.g. `vcto sync --cached` against the
  container's ledger). Live GitHub/Linear sync and PR dispatch need
  credentials and the Linear bridge, which are intentionally out of
  scope for this lightweight profile.
- The reflex SLM judge is disabled in the shipped profile
  (`reflex.judge.enabled: false`); heuristics-only judging keeps the
  container small and deterministic. Re-enable pointing `endpoint` at
  the host gateway if your host Ollama serves the judge model.

## Quickstart (OrbStack on macOS)

```sh
orb start   # or open OrbStack; docker then runs in its Linux VM

cd deploy/container
cp .env.example .env        # optional: add provider keys / workspace path

docker compose build
docker compose run --rm temper              # interactive TUI in /work
docker compose run --rm temper version
docker compose run --rm temper run "your goal" --plain
docker compose run --rm --entrypoint opencode temper run --model ollama-cloud/<model> "your goal"
```

Plain Docker (any Linux host) works identically; OrbStack is just the
usual local runtime. `docker compose up` runs the TUI attached;
`docker compose run --rm` is preferred for one-shots.

## Layout

| Path | Purpose |
|---|---|
| `Dockerfile` | Multi-stage build (repo root context) → Alpine + static binary + pinned OpenCode CLI (musl, arch via `TARGETARCH`) |
| `compose.yaml` | Service, mounts, limits (1 GiB / 2 CPU / 256 pids), healthcheck (`temper version`) |
| `config/temper.yaml` | Lightweight profile: native agent, host-first providers |
| `.env` (ignored) | Provider keys + `TEMPER_WORKSPACE`; never committed |

State: the workspace mount (default: this repo checkout; override with
`TEMPER_WORKSPACE` in `.env`) is read-write at `/work`. Config and local
ledgers live in `./config` on the host (`*.db` is gitignored), so
`docker compose down` / container removal loses nothing.

## Update

```sh
docker compose build        # rebuilds from the current checkout
docker compose run --rm temper version
```

## Security notes

- Keys live only in `.env` (gitignored) and are passed via `env_file`.
- The workspace mount is the repo you point it at — the native agent's
  shell tool runs inside the container with that mount writable. Treat
  it as running temper locally, because it is.
