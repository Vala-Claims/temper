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

## Factory mode (spark replacement)

When spark is down, the `factory` compose service runs the whole VCTO
factory in-container — the container equivalent of spark's systemd user
units (`deploy/systemd/`). A shell loop (`entrypoint-factory.sh`) runs a
continuous PR watcher plus passes on the same cadences: merge gate 2m,
comment-fix/pr-fix 5m, worker health 15m, conductor 30m, triage sweep
hourly (--apply; writes criteria, assignee, and Todo state), and
dispatch whenever the watcher checkpoint changes.

```bash
cd deploy/container
docker compose --profile factory up -d factory
docker compose --profile factory logs -f factory
```

Requirements before first start:

- `GH_TOKEN` in `.env` (repo + workflow scopes). The loop warns and the
  GitHub passes fail until it is set.
- Linear OAuth profile `work`, bootstrapped interactively once (tokens
  persist under `config/linear-mcp/` in the bind mount):

  ```bash
  docker compose --profile oauth run --rm oauth \
    vcto linear connect --profile work
  ```

  The `oauth` service uses host networking: mcp-remote's callback
  binds 127.0.0.1:22227 in-container only (a published port alone
  cannot reach a loopback bind — probed), so host networking puts
  that listener on the host loopback and the browser redirect lands
  directly (probe-verified on OrbStack; `EXPOSE 22227` documents the
  port). Fallback without host networking: run the plain
  `docker compose --profile factory run --rm factory temper vcto
  linear connect --profile work` and paste the full callback URL
  back into the same terminal when the bridge prompts. Codes expire
  within minutes; if rejected, rerun. Without a completed bootstrap
  the conductor pass is skipped (its bridge would otherwise wait on
  authorization indefinitely and stall the sequential loop); all
  other passes run normally.
- Codex worker auth: `.codex-home/auth.json` (gitignored) — copy the
  host's `~/.codex/auth.json` there. Rotation divergence applies: whichever
  Codex (host or container) refreshes first invalidates the other's
  refresh token (OpenAI reuse detection). Prefer one active consumer.
- Codex quota comes from the host: temper execs `hermes quota status`,
  and the image ships a shim (`hermes-shim.sh`) that prints a snapshot
  the host's real Hermes CLI writes every 10m into `vcto/`. Install the
  host refresh from the template in this directory:
  `sed "s|__REPO__|$PWD|g; s|__HERMES__|<path-to-hermes>|g" com.vala.temper-hermes-quota.plist > ~/Library/LaunchAgents/com.vala.temper-hermes-quota.plist`
  then `launchctl bootstrap "gui/$(id -u)" ~/Library/LaunchAgents/com.vala.temper-hermes-quota.plist`
  (the template header carries the same instructions). Temper rejects
  snapshots ≥15m old, so a stopped host refresh fails closed to the
  unmetered opencode worker. The host Mac must stay awake for Codex
  dispatch eligibility (factory passes run regardless).
- Policies in `vcto/` are reconstructed for `Vala-Claims/temper`
  (trusted login `james-see`, workers `container-opencode`/`container-codex`,
  merge/review Linear handoff with the spark team pin). **Review them
  before first `--apply` start** — they were rebuilt from the policy
  schemas and the recorded spark values, not copied from spark. Policy
  files must be `0600`; the entrypoint tightens modes at boot. The hourly
  triage *apply* path stays off exactly as on spark (no `vcto.triage`
  section in the container profile; add one to enable).
- Alerts are off until `vcto/alert-policy.json` exists (needs a Slack
  channel target); the loop picks it up automatically when present.

**Never run factory and spark at the same time** — two writers on one
repository. Stop the factory before spark returns:

```bash
docker compose --profile factory down
```

The factory ledger (`vcto/vcto.db`) is fresh and local; spark's ledger
stays on spark. Reconcile the two when spark returns.
