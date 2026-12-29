# deploy/container — lightweight local temper (OrbStack / Docker)

A minimal, disposable way to run temper on your own machine when the
usual hosts are unavailable: one static binary in a small Alpine image,
tight resource limits, and bind-mounted workspace + config so nothing
stateful lives only inside the container.

## Scope (v1, honest limits)

- **Native agent only.** The image bundles temper's built-in agent
  (shell/read/write/patch/search/git tools). External agent CLIs
  (omp, Claude Code, Codex, ...) are not installed — dispatches that need
  them stay on hosts that have them.
- **Providers:** host Ollama on the Mac (via `host.docker.internal`) or a
  cloud API key from `.env`. No key is required to start the container.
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
```

Plain Docker (any Linux host) works identically; OrbStack is just the
usual local runtime. `docker compose up` runs the TUI attached;
`docker compose run --rm` is preferred for one-shots.

## Layout

| Path | Purpose |
|---|---|
| `Dockerfile` | Multi-stage build (repo root context) → Alpine + static binary |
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
