# Temper

**Temper is a Vala product that supervises coding agents.**

Free to self-host for [noncommercial use](#license). For commercial work,
see [Hosted Temper](https://temper.baby/hosted/) (coming soon).

Temper has two parts in one repo. **Supervision** supervises coding agents
and models: it measures whether they are making progress, detects stalls
and loops, changes strategy, and verifies outcomes. It is not another
monolithic coding agent. It sits **above** them. **VCTO** is the product
surface built on that engine: it watches GitHub and Linear, dispatches
agents to tickets and PRs, and owns the ledger the dashboard reads. New
user-facing behaviour belongs in VCTO; supervision changes belong in
`internal/run`, `internal/reflex`, `internal/arbiter` and
`internal/evaluator`. See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#product-decision).

```text
Goal → Plan → Action → Observation → Progress evaluator
                                      ├── progressing → continue
                                      ├── uncertain   → investigate
                                      ├── stalled     → replan
                                      ├── looping     → intervene
                                      ├── regressing  → rollback
                                      └── complete    → verify + stop
```

## Start here

Use the [user guide](docs/USER_GUIDE.md) to try an offline dashboard snapshot, supervise a coding run, or preview Linear triage on a headless host. The [architecture diagrams](docs/ARCHITECTURE.md#high-level-system) show what runs locally and which commands can change upstream data.

Publishing a release is covered separately in [the release guide](docs/RELEASING.md).

## Install

With [Go 1.27.5 or newer](https://go.dev/dl/) installed, run:

```bash
curl -fsSL https://raw.githubusercontent.com/Vala-Claims/temper/main/install.sh | bash
```

Or install the same module directly:

```bash
go install github.com/Vala-Claims/temper/cmd/temper@latest
```

## CLI

```bash
temper                         # TUI splash + goal input
temper run "fix the auth tests" # live TUI run
temper run --plain "..."        # CI / no alt screen
temper debug                   # same as temper, verbose logs
temper run --debug --plain "..." # events + slog on stderr
TEMPER_DEBUG=1 temper run "..."
temper inspect <run-id>
temper continue <run-id>
temper config show
temper config path
temper version
```

On a TTY, `temper` and `temper run` open an OpenCode-style TUI (subscriber; runtime is source of truth). `--plain` logs events to stdout.

A completed run is **verified** only when a configured evaluator (`evaluator.test` / `evaluator.compile`) passes on its finishing step; otherwise it is shown as `completed (unverified)` in the TUI and as `verified=false` by `temper inspect --plain` and `temper continue --plain`. With no evaluator configured, `temper run` warns at start and `temper doctor` lists the gap, suggesting a command for the project type (e.g. `go test ./...` for Go) — the suggestion is never run automatically. Set it in [`examples/temper.yaml`](examples/temper.yaml).

`temper debug` (or `--debug` / `TEMPER_DEBUG=1`) writes verbose slog: provider probes, routing, each tool request/result, reflex assessments, judge skip/call, and state transitions. With the TUI, logs go to `.temper/debug.log` so the alt screen stays clean. `--plain --debug` also writes slog to stderr.

### VCTO snapshot preview

Try the offline dashboard snapshot with the bundled sample data:

```bash
go run ./cmd/temper vcto snapshot \
  --fixture internal/vcto/testdata/factory.json \
  --as-of 2026-11-18T02:00:00Z
```

Expect two open PRs (including a draft), one issue in review, one in progress,
and `completed_last_24h: 1`. The v1 JSON includes a source observation time
for GitHub and Linear. Completion counts unique issues whose latest state is
Done and whose transition falls in `(as-of − 24h, as-of]`; reopened issues do
not count. Omit `--as-of` to use the current time. This preview reads only the
fixture and does not call GitHub, Linear, Slack, or any agent.

### Connect Linear MCP

```bash
go run ./cmd/temper vcto linear connect --profile work
```

With Node.js and `npx` installed, the command opens Linear's browser OAuth flow
the first time. Select your workspace and authorize read and write access.
It verifies that the full MCP endpoint advertises both read and write tools,
without changing any issues. If you authorized the earlier read-only endpoint,
run the command again to grant the new scopes. The OAuth cache is kept under
`temper/linear-mcp/work` in your OS user config directory. Use a separate
`--profile` for each workspace; omit the flag to use `default`. No Linear API
key is needed.

### VCTO read-only reconciliation

```bash
go run ./cmd/temper vcto sync --profile work --linear-team TEAM_UUID
```

The scan reads every enrolled GitHub repository and Linear team and prints one
observation. Reconciliation never guesses: it reports mismatches and refuses
conflicting observations instead of normalizing them silently. Every live sync
appends one **history fact row** to the local ledger (`.temper/vcto.db`),
keyed by enrolled scope and minute bucket — a rerun inside the same minute
replaces the row instead of duplicating it, and an out-of-order write is
refused rather than retro-written. The fact mirrors the emitted snapshot's
counts (open PRs, in review, in progress, completed 24h, backlog total).
Issue creation timestamps feed the new-24h count: if any observed issue
lacks one, the count is stored absent, never as a quiet zero.

`temper vcto sync --cached` re-renders the last complete observation without
contacting GitHub or Linear — and appends nothing to history.

`temper vcto sync --operations` attaches a read-only, time-windowed
`operations` rollup to the snapshot: queue depth/age, active claims, distinct
PRs, run outcomes, review-report availability, run latency, worker utilization,
and explicitly observed costs. It reads the local watcher checkpoint
(`--watch-state`, defaulting to `~/.config/temper/vcto/pr-watch.json` when
present), the VCTO ledger (`--db`), and the run store (`--runs-db`, defaulting
to `<checkout>/.temper/temper.db` when present); `--window` sets the window
(default `48h`). Missing sources, stale observations, and costs without an
explicitly observed `cost_usd` field are shown as unavailable/unknown rather
than zero or estimated. Repeated polls and previews never count as runs. The
macOS dashboard's **Sync now** passes `--operations` and available paths, and
renders the rollup in Overview.

`temper vcto sync --history [--window 48h | --window 7d]` returns the stored
fact series oldest→newest (`{"series": [...]}`) straight from the ledger,
with per-repo open-PR breakdowns and the issue identifiers behind every
count. A fresh ledger is an empty series. Combine `--history` with only
`--repo/--linear-team/--db` — it reads no upstream.

<details><summary>History rows: schema and guarantees</summary>

`vcto sync` writes into `snapshot_history` in the vcto ledger (schema version
2; v1 ledgers upgrade in place, preserving observations and journal claims).
Rows are append-only facts: no gap-filling, no backdating — a missed hour is
a missing hour. The `new_24h` field is nullable; identifiers behind every
count are stored for the activity feed.

</details>


Authenticate `gh` for the enrolled GitHub repositories and use the same Linear
OAuth profile you authorized with `vcto linear connect`.
Run one complete scan (repeat `--repo` or `--linear-team` for additional scopes):

```bash
go run ./cmd/temper vcto sync --profile work --linear-team YOUR_LINEAR_TEAM_UUID
```

VCTO commands pick the active repository in this order: `--repo` flag,
then `vcto.default_repo` in your Temper YAML config, then the `origin`
remote of the current Git checkout (if it is a GitHub URL), then the
shipped default `Vala-Claims/temper`. Run `temper vcto target` to see which
source won — the `source` field reports `flag`, `config`, `git`, or
`default`. Repeat `--repo` on `sync` to scan multiple repositories; the
first is the active target. The auto-detect means that from inside a
checkout, `temper vcto review --pr N` or `temper vcto schedule` works
without an explicit `--repo`.
The sync JSON and dashboard show the active repository, including when it has
no open PRs. Sync remains observe-only, still requires explicit Linear team
enrollment, and does not fall back to the default repository if the chosen repo is inaccessible.
See the [rollout runbook](docs/VCTO_ROLLOUT.md) for pilot and rollback steps.

Run the same command with `--cached` to view the last complete scan without
credentials or network requests. The cache is keyed by the exact enrollment,
kept in `.temper/vcto.db` by default, and preserves upstream observation times.
A partial scan exits with an error and leaves that cache unchanged. The command
only reads GitHub and calls Linear MCP's `list_issues`, even though the OAuth
connection can support writes in other workflows. Each stored issue keeps its title plus priority, assignee, project, cycle, labels, and tags when Linear returns them. A matching ticket ID in a PR branch is only a
candidate link, not permission to act. Linear counts Done using `completedAt`;
for other statuses, the live view uses the issue's last update as its timestamp.

To exercise sync and cached recovery with synthetic data and no credentials:

```bash
go test ./internal/cli -run '^TestVCTOSyncCommand$' -v
```

### Preview Linear triage

For unattended routing, use [triage sweep](docs/TRIAGE_SWEEP.md). Sweeps
preserve each ticket's existing priority. The following command is for a
single issue and proposes Urgent instead.

`temper vcto triage ISSUE --profile work --linear-team TEAM_UUID --repo OWNER/REPO --owner USER_UUID`
uses your Linear OAuth profile to preview an explicitly routed issue. It proposes
Urgent priority, the supplied assignee, Todo, and the active cycle. It reports
blockers rather than guessing when acceptance criteria are missing, dependencies
cannot be cleared, or the issue already has a different owner or cycle. A ticket
should have an `Acceptance criteria` Markdown heading with at least one bullet.
The preview never updates Linear or starts a coding agent. To apply it to the
same issue, rerun with `--apply --expected-updated-at TIMESTAMP`, using
`expected_updated_at` from the preview. Temper rechecks the issue immediately
before the update and verifies Urgent priority, assignee, Todo, and cycle by
reading it back. Linear does not support an atomic revision check, so this
cannot rule out simultaneous edits by other clients. Use the same `--db`
ledger across operators; an uncertain attempt is not retried automatically.
Applying triage does not launch an agent or create a PR.

Add `--decider` to the preview (never `--apply`) to consult the configured
advisory decision model: it asks whether the issue conveys urgency and, with
`--repositories "OWNER/REPO,OWNER/REPO"`, which declared candidate repository
should own the issue. The `decider` block is display-only — it never
satisfies a blocker, feeds `--apply`, or overrides the explicit `--repo`
mapping, and a down decider leaves the block absent rather than failing the
preview. A suggestion outside the declared candidate set renders nothing.

Use `temper vcto handoff ISSUE --profile PROFILE --linear-team TEAM_UUID --repo OWNER/REPO --owner USER_UUID --pr NUMBER --head SHA`
to preview linking an existing open, non-draft PR to its Linear issue. The PR
branch must identify the issue unambiguously, and the issue must already be
In Progress or In Review. Add `--apply --expected-updated-at TIMESTAMP` using
the preview timestamp to link the PR and move the issue to In Review without
changing its assignee. Temper verifies the resulting link and status and does
not automatically retry an uncertain update.

### Preview quota-aware worker selection

```bash
go run ./cmd/temper vcto dispatch --fixture internal/vcto/testdata/dispatch.json --as-of 2026-11-18T02:00:00Z
```

The fixture selects Codex because Cursor's weekly quota is exhausted. It also
shows why capacity-limited or unknown-quota workers were skipped. Selection
uses Temper's hard routing rules and requires explicit repository and role
enrollment. The preview does not contact providers or launch workers.

Add `--decider --goal "JOB CONTEXT" --models "WORKER=MODEL,WORKER=MODEL"` for
an advisory harness suggestion: the decider ranks only the post-gate pool (a
worker the eligibility gates refused is never scored), Cursor candidates are
restricted to plan-quota models (`composer-*`/`gpt-*`) unless
`--cursor-add-on-ok` confirms the add-on meter, and the `decider` block is
display-only — the hard routing rules and the operator's `--worker`
authorization stay authoritative, and a down decider leaves the block absent.

Add `--hermes-quota` to read the local Hermes quota plugin cache rather than
using the fixture's quota values. Optionally select a Hermes account profile
with `--hermes-profile NAME`. Set `hermes_quota_key` on each worker to the
exact entry in `hermes quota status --cached --json` that meters that worker's
account (for example `cursor`, `openai-codex`, or `ollama`). Temper does not
guess account matches or refresh Hermes on your behalf. A missing, unavailable,
or stale quota leaves that worker ineligible; fixture quota is not a fallback.
The fixture must still supply fresh worker health and capacity observations.

### Pause new dispatches (worker, repository, or factory)

```bash
# preview first (writes nothing), then --confirm
temper vcto pause --scope worker --target cursor --until 2026-11-23T18:00:00Z --reason "deploy window" [--confirm]
temper vcto pause --scope factory --until 2026-11-23T18:00:00Z --reason "hold" [--confirm]
temper vcto pause list
temper vcto pause lift --scope worker --target cursor [--confirm]
```

A pause is durable in the shared vcto ledger and **honored by the dispatch
gates exactly like quota**: paused workers (or everything under a repository
or factory pause) render ineligible in `dispatch` previews — with the reason
named verbatim — and `dispatch launch` / `assign --apply` refuse
pre-reservation. Pausing affects **new dispatches only**: running work is
never killed, and releasing a verified-failed claim stays `dispatch
resolve`'s job. Expiry auto-clears on read; `lift` verifies removal by
re-reading. Every set/lift is preview-first (`--confirm` writes) and names
its operator attribution. The dispatch preview also consults the ledger
(`--db`, same default) so a pause is visible before it is ever hit.

### Launch one approved build

`temper vcto dispatch launch --workers INVENTORY.json --checkout PATH --job ID --worker WORKER --model MODEL --goal GOAL`
starts one approved worker in an isolated worktree. The inventory uses the dispatch
preview's JSON shape with a `build` request. Use `native` / `ollama-cloud`
with the Hermes `ollama` quota entry, `codex` / `openai` with `openai-codex`,
`cursor` / `cursor` with `cursor`, `claude-code` / `anthropic` with `anthropic`,
or `muse` / `meta` with `muse`. OpenCode and OMP are unmetered: use
`opencode` / `opencode` with `opencode`, or `omp` / `omp` with `omp`. For
`omp` / `spark` with `omp`, specify an exact `spark/MODEL` rather than a fuzzy name.
Use the same account for the worker and its Hermes quota profile. Codex must
be logged in with ChatGPT, not an API key; it runs in `workspace-write` mode
with tool network access disabled. Cursor requires the `cursor-agent` CLI and
an existing browser login. It enables Cursor's sandbox without overriding
workspace trust, command approval, or MCP approval. If Cursor rejects an
untrusted worktree, review and approve it through Cursor's normal workflow.
Cursor also bills two separate meters: its plan quota (the Hermes cache
covers it) and a monthly add-on usage cap that `cursor-agent` exposes no
command to read (`status`, `about`, and `models` report no usage), so the
add-on spend is unobservable to a dispatch preflight. Verified plan-quota
models are `composer-*` and `gpt-*`; the `claude-*` family is verified to
bill the add-on cap, and every other model id has an unknown meter. Launching
any other model through the Cursor adapter is refused before the reservation
is taken — it names the meter and suggests a `composer-*`/`gpt-*` model, and
runs only when you pass `--cursor-add-on-ok` to accept the unobserved meter.
Claude Code requires the `claude` CLI and an existing Claude subscription login.
The launcher does not pass API keys, requires Claude's shell sandbox to be
available, and does not load local MCP configurations.
Muse requires the `muse` CLI and an existing Muse subscription login.
It reads the subscription allowance through `muse usage --json` and converts
it to the standard quota format.
The launcher requires fresh health,
capacity, and cached quota data, and verifies that the checkout's GitHub origin
matches the requested repository. It starts from the local checkout's HEAD in
a new Git worktree, and does not switch providers or agents mid-run.

Native builds run the native agent's normal tools: a worktree is **not** a
security sandbox. Use a trusted checkout, inventory, and operator-approved goal. Keep
using the same `--db` ledger and stable `--job` ID to prevent duplicate runs.
Temper records the run ID and terminal state when it can verify them; an
uncertain run keeps its reservation. This command does not automatically
publish a branch, open a PR, or update Linear.

`temper vcto dispatch resolve --job ID --repo OWNER/REPO --worker WORKER --run-id RUN --confirm`
releases a held claim once the run's outcome is verifiable. Retrying the
job never relaunches it (the job stays reserved for deduplication), so a
run that reached a terminal state by another route — an agent crash, a
failed resume — must be resolved here before worker capacity is available
again. The outcome is read from the run store, never typed by the operator:
a non-terminal or missing run is refused and the claim stays held. Use a
new stable `--job` ID for an explicitly authorized retry.

### Launch a dispatched build from a triaged Linear issue

`temper vcto assign ISSUE --profile X --linear-team UUID --owner UUID --repo ORG/REPO --worker ID --model M --job JOB`
previews a build for one triaged Linear issue: it reads the issue through the
Linear MCP, verifies that the status is unstarted (Todo) and the assignee
matches the configured owner, and derives the agent goal from the issue title
and description. The preview lists any blockers (wrong status, missing title
or description, mismatched assignee) and the exact goal that would be sent.
Like triage, the preview accepts `--decider` (with the optional
`--repositories` candidate list) for advisory, display-only suggestions;
`--apply` output is unchanged by the decider.

Add `--apply --workers INVENTORY.json --checkout PATH --expected-updated-at TS`
to run `dispatch launch` with the derived goal. The expected timestamp must
match the preview revision so a stale assign cannot race a concurrent Linear
update. A selected Cursor worker accepts the same `--cursor-add-on-ok`
confirmation as `dispatch launch` for models whose usage meter Temper cannot
observe. Once the dispatch is confirmed (a run ID exists), apply also moves
the issue **Todo → In Progress** with the same guard discipline (expected
revision, ledger claim, exact-state read-back) — `handoff` requires the
issue to be started, and nothing else in the chain performs this transition.
A dispatch that returns no run ID leaves the issue in Todo and fails loudly.
Pair with `temper vcto publish --issue` to open the PR and
`temper vcto handoff` to move the issue to In Review.

### Publish a completed run as a pull request

`temper vcto publish --run-id ID --title TITLE --base BRANCH --issue VAL-N [--body BODY] [--draft]`
completes the bridge from a dispatched run to a reviewable PR. It loads the
run from the shared store, confirms it is in the `completed` state and that
its worktree is still on the expected dispatch branch, stages any
uncommitted agent output, records a commit using your Git identity and signing settings,
renames the branch to `temper/<issue>-<run-id>`, pushes it to `origin`, and
opens a GitHub PR with `gh`. Use `--author` and `--email` only to override the
name and email. Temper does not require GPG. If Git cannot create the commit,
including when configured signing fails, Temper stops before pushing.

The command re-reads the PR after creation and fails unless GitHub confirms the expected
head SHA and branch. **Pass `--issue` on every full-cycle pass**: the
issue-qualified branch name is what lets `temper vcto handoff` link the PR to
its Linear issue (a bare `temper/<run-id>` branch is rejected by handoff's
unambiguous-identification guard). Pair with `temper vcto handoff` — run it
immediately after publish and **before** any merge, since `handoff apply`
requires an open PR and a merged PR can never be handed off. See the
[full-cycle chain order](docs/VCTO_ROLLOUT.md#full-cycle-chain-order) for the
complete triage-to-closure sequence.

### Inspect a PR's review gate

Run `temper vcto review --repo OWNER/REPO --pr NUMBER` with an authenticated
`gh` CLI. The report identifies qualifying approvals on the current head and
blocks readiness when GitHub doesn't report satisfied reviews, a clean merge,
and successful required checks. Bots count only when explicitly listed with
`--trusted-bot LOGIN`. This is a read-only report, not merge authorization;
it does not request reviews, send Slack messages, or merge PRs.

### Connect Slack once (OAuth) instead of pasting tokens

`temper vcto connectors slack connect` installs the bundled Slack app
(`docs/slack-app-manifest.json`) through a standard OAuth flow: it opens
your browser to Slack's consent screen, receives the callback on
`http://127.0.0.1:18765/callback`, exchanges it for a bot token, verifies
the token against `auth.test`, and stores it in the **macOS Keychain**
(service `dev.temper.connectors`) — the token never touches a file. The
Slack app must have that exact redirect URL registered (OAuth &
Permissions → Redirect URLs).

Related commands: `… slack status` (prints `connected` plus a redacted
credential summary — never the token) and `… slack disconnect`. Run
`temper vcto connectors list` for a read-only rollup across every known
connector: a JSON array of `{name, connected, credential}` (credential is
the same redacted summary, present only when connected; a platform with no
credential store reports `connected: false` with a `reason` instead of
erroring). It never prompts, writes, or opens a browser. Configure
the public client ID under `vcto.connectors.slack.client_id` in your
Temper YAML, or pass `--client-id`. If the Slack app was created with a
client secret, also set `vcto.connectors.slack.client_secret` — Slack
rejects the token exchange without it (`bad_client_secret`). Both values
belong in a local, gitignored config; the token itself lives only in the
Keychain.

Every command that posts to Slack reads the credential in this order:
`SLACK_BOT_TOKEN` in the environment first (existing automation is
unchanged), then the stored connector. Neither present → an error tells
you to run `connect`. Requires macOS; on other platforms set
`SLACK_BOT_TOKEN`.

`temper vcto review remind --repo OWNER/REPO --pr NUMBER --head SHA --channel CHANNEL_ID --reviewer USER_ID`
previews the current GitHub gate. Add `--apply` to post (via the connected
credential or `SLACK_BOT_TOKEN`);
use a bot with `chat:write` in the intended channel and choose an independent
reviewer. Use the same `--db` ledger for every invocation. This sends at most
one request per PR head and one threaded escalation on a later invocation
after `--escalate-after` (default 24h; `0` disables escalation). If delivery is
uncertain, the ledger suppresses retries pending operator verification.

`temper vcto review merge --repo OWNER/REPO --pr NUMBER --head SHA` also
previews by default. Add `--apply` for a standard GitHub squash merge only if
the gate passes. It sends the expected head SHA to GitHub, never uses an
admin override, and reports a merge only after GitHub confirms it.

### Run one review-and-merge pass over a repository

`temper vcto schedule --repo OWNER/REPO` inspects every open PR in one pass
and prints a JSON report of the action each one would take: `merge`, `notify`,
or `skipped` (with blocking reasons). Preview mode is read-only and requires
only an authenticated `gh` CLI. Add `--trusted-bot LOGIN` to accept specific
bot approvals, and `--max-prs N` (1–100) to bound the batch.

Add `--apply --channel CHANNEL_ID --reviewer USER_ID` (with Slack connected
via `temper vcto connectors slack connect` or `SLACK_BOT_TOKEN` set)
to post one review request per PR that needs it, and one threaded
escalation on a later invocation after `--escalate-after` (default 24h). The
shared `--db` ledger (default `.temper/vcto.db`) dedupes requests so the same
head is never pinged twice. Protected merges are previewed unless
`--merge-authorized` is also set — the gate is still checked first and the
merge only runs for PRs with a qualifying current-head approval and all
required checks green.

### Check an acceptance evidence bundle

```bash
go run ./cmd/temper vcto acceptance --bundle internal/vcto/testdata/acceptance.json --as-of 2026-11-18T02:00:00Z
```

The preview checks that every declared PR and target has the expected revision
observed before and after the run, every required criterion has a passing result
and an HTTPS evidence link, and no manual work is pending. Evidence older than
24 hours is blocked.

`temper vcto acceptance results --report PATH [--evidence BASE_URL]` normalizes
a test-runner report into per-criterion acceptance results. It reads either
the Temper-native results shape or a Playwright JSON reporter file
(`{"suites":[{"specs":[…]}]}`), mapping test titles to criterion IDs (whitespace
collapses to dashes, lowercased) and test statuses to `pass` / `fail` —
`timedOut` counts as a failure and a `skipped` test is rejected outright,
since acceptance evidence cannot silently drop unrun criteria. The output is
the `results` array `acceptance assemble` consumes. `--evidence BASE_URL`
fills in `BASE_URL/<criterion>` for passing criteria that lack a
per-criterion link; the command errors if any passing criterion still has
no HTTPS evidence URL.

`temper vcto acceptance assemble --input INPUT.json` builds a verified
acceptance bundle from the output of an acceptance run. The input JSON
pairs two `observe` outputs (before and after the run) with the per-PR
changes, the per-criterion results produced by whichever acceptance
runner the operator chose, and any outstanding manual work. The
assembler enforces shape: target and revision must match between the
changes and the observations, every declared criterion must have exactly
one result, passing results must carry an HTTPS evidence URL, and the
observation window must bracket the test run. It emits the same bundle
JSON shape consumed by `temper vcto acceptance` (preview) and
`temper vcto acceptance close`.

`temper vcto acceptance observe --target NAME` attests the currently
deployed revision for one target declared under `vcto.acceptance.observers`
in your Temper YAML config. Targets are operator-named (the name must match
the `before.target` / `after.target` field in the acceptance bundle). The
observer is pluggable: today `kind: gcp-iap-ssh-git` reads the deployed
Git SHA via `gcloud compute ssh --tunnel-through-iap … "git -C PATH
rev-parse HEAD"`, which matches instances with no public IP, and
`kind: git-revision` checks a remote ref with a read-only
`git ls-remote OWNER/REPO REF` — "merge is deploy" semantics for
repositories released from the branch itself (CLIs, libraries), configured
with `repository:` and an optional `ref:` (default `main`). Only the ref's
tip counts as deployed: a revision that exists only on an unmerged branch
is never reported as live. The command
emits `{target, revision, at}` JSON suitable for the acceptance bundle's
`before` or `after` observation. The attestation is a pure read; it does
not mutate the instance. New observer kinds (Cloud Run, Kubernetes, HTTP
health endpoints) can be added without changing the CLI surface — repos
declare which kind their deployment uses in config, so Temper does not
hard-code any one deployment shape.

Once the bundle is verified, `temper vcto acceptance close ISSUE --bundle PATH --linear-team UUID --owner UUID --repo ORG/REPO`
previews the Linear transition from In Review to Done. The command re-runs
the bundle check, reads the issue through the Linear MCP, confirms it is In
Review and assigned to the configured owner, and locates the unique Done
status for the team. Add `--apply --expected-updated-at TS` to transition
the issue; the ledger (default `.temper/vcto.db`) dedupes concurrent
attempts, and the transition is only reported after a read-back confirms
`statusType=completed`.

Before the issue says Done, apply posts an **evidence comment** on the
issue — what was verified, when, and an idempotency marker binding it to
this issue and revision — and reads it back. If the comment cannot be
written or verified, the close fails with the issue still In Review and the
journal claim retained: the record must exist on the issue before the issue
claims completion. A retried close recognizes its own marker and never
double-posts.

This is an offline consistency check on the preview path: it does not attest
deployments, verify artifact access, run production tests, or close Linear issues.

### Advisory decision model (decider)

Temper can optionally consult a local **decision model** — a Strands Decider
checkpoint served by the `strands-decider` package (Apache-2.0, not an Ollama
model — it is a LoRA + readout head on Qwen3.5-2B-Base with its own server
process) — to render *advisory* suggestions: which enrolled repository owns an
unmapped triage ticket, or which gate-eligible worker/model should run a job.
The desktop app starts `strands-decider serve` when the switch is turned on and the server is not already up, and stops the process it started when the switch is turned off. Checkpoints download through Hugging Face's default hub cache (`~/.cache/huggingface/hub`, unless `HF_HUB_CACHE`, `HF_HOME`, or `XDG_CACHE_HOME` is set). The package does not use a separate model directory. To run it by hand:

```bash
pip install "strands-decider[mlx]"   # Apple-silicon extra ships in v0.4.0+
strands-decider serve StrandsAgents/strands-decider-2B-qwen3.5-v1-2610 --port 8377 --device mlx
```

```yaml
vcto:
  decider:
    kind: strands-http
    url: http://127.0.0.1:8377
    checkpoint: StrandsAgents/strands-decider-2B-qwen3.5-v1-2610
```

`temper vcto decider status` reports `{enabled, reachable, checkpoint, device, ...}`
from the server's `/health`; a probe never sends questions. The advisory rule
is absolute: the decider never gates, blocks, or auto-acts at any confidence
band — every guard in the chain (quota, health, capacity, meter, revision,
authorization) stays authoritative, and a down server leaves advisory fields
absent rather than blocking. Options are runtime-defined per request, so
consumers pass only the pool or repo set the hard gates already admitted.
An invalid `vcto.decider` entry is rejected with an error, never silently
downgraded to disabled.

`temper vcto decider configure --enable --url http://127.0.0.1:8377
[--checkpoint ID]` / `--disable` persists or removes the switch — the one
write surface behind the native dashboard's "Decision model" toggle. The
write target follows the config precedence (`--config` pinned file, else the
topmost loaded file), and the result is verified by re-reading before
success is reported. The native dashboard shows green "running", gray
"disabled", orange "unreachable" with the reason, and unknown for an older
CLI; toggling shells this same command.

### Native macOS dashboard

When available, download the signed, notarized DMG from the repository's
[Releases](https://github.com/Vala-Claims/temper/releases) page (assets named
`TemperDashboard-<version>.dmg`). It opens on macOS 15+ with no
Gatekeeper warning and no build tooling required. See
[docs/DASHBOARD_RELEASE.md](docs/DASHBOARD_RELEASE.md) for how those
releases are built and how to cut a new one.

To build from source instead, on macOS 15 or newer with Xcode and XcodeGen installed:

```bash
xcodegen generate --spec desktop/project.yml
xcodebuild -project desktop/TemperDashboard.xcodeproj -scheme TemperDashboard \
  -configuration Debug -derivedDataPath desktop/build build
open desktop/build/Build/Products/Debug/Temper.app
```

On launch the app watches `~/.config/temper/vcto/dashboard-snapshot.json`
when that file exists; otherwise it shows bundled sample data. Use **Open
Snapshot…** (⌘O) to point at another export. The VCTO ledger for pause,
dispatch, ask, and assign panels lives at `~/.config/temper/vcto/vcto.db`
(independent of which checkout you sync from). Set the **checkout path**
in **Settings…** so run-store and assign launch commands resolve `.temper/` in
your clone. Set **Workers inventory JSON** there too when you want Sync now to
probe live Cursor/Hermes/OpenCode sessions and merge scoped occupancy into
worker `active` counts (`--workers` + `--checkout`).

**Settings… → Repositories** stores each watched GitHub name (`owner/repo`) and
its local checkout in `~/.config/temper/vcto/repositories.json`. Add and remove
happen there. **Sync now** passes that list as `--repo` and uses the selected
repository’s path as `--checkout` (the first stored path when All repositories
is selected). A missing file is filled once from the previous single checkout
when its `origin` is a GitHub URL.

**Assign work** picks the worker from `~/.config/temper/vcto/workers.json`,
which the app creates with Cursor, Codex, Claude Code, Muse, OpenCode, and OMP enrolled for
the monitored repositories. Choosing a worker selects its default model:
Cursor `composer-2.5`, Claude `claude-sonnet-4-6`, OpenCode and OMP
`ollama-cloud/kimi-k2.7-code`, Muse `muse-spark-1.3`. The
job id is `assign-` plus the issue identifier.
The Cursor add-on confirmation appears only for a Cursor model outside
`composer-*` and `gpt-*`, which bills Cursor’s unread $20 add-on cap.
Every dashboard CLI invocation is appended to
`~/.config/temper/vcto/dashboard.log` (argv, exit code, stdout, stderr),
including an assign click that returns before the process starts. The assign
section shows that record. **Settings… → Review** stores the Slack channel,
Slack reviewer, override reason, and the Confirmed switch. Confirmed stays
off until checked; only then does Override run the audited bypass.

**Sync now** runs `temper vcto sync` into the home snapshot (profile defaults
to `work` in Settings). The same profile applies to the dashboard's other Linear
actions, including handoff and conductor passes. **Control** requires a CLI
with `temper vcto conductor --once --json` support.

### Running a headless sweep with one setup command

On a fresh Debian host (runner) with `temper` on `$PATH` and `npx`:

```bash
temper vcto setup --team TEAM_UUID --owner USER_UUID --repo Vala-Claims/temper \
  --profile work --db "$HOME/.config/temper/vcto/vcto.db" \
  --enricher-url https://model.example.org/v1 --enricher-model qwen4-35b-a3b \
  --install-systemd --dry-run
temper vcto setup --team TEAM_UUID --owner USER_UUID --repo Vala-Claims/temper \
  --profile work --db "$HOME/.config/temper/vcto/vcto.db" \
  --enricher-url https://model.example.org/v1 --enricher-model qwen4-35b-a3b \
  --install-systemd
```

The timer runs `temper vcto conductor --triage --review --once` at :00 and :30. Each pass observes PRs, previews Linear triage and selects a review provider. It does not start a reviewer or write to GitHub or Linear. Use the Linear profile authorized with `temper vcto linear connect`. The separate `--quota-profile` option on `conductor` selects a Hermes account. See the [headless runbook](docs/TRIAGE_SWEEP.md#running-it-on-an-always-on-host-runner) for provider selection, quota refresh and the one-writer rule.

Optional services run independently of the conductor. `setup --install-systemd` does not install them:

- [GitHub PR watch](docs/TRIAGE_SWEEP.md#fast-github-pr-watch-optional): `temper vcto watch-prs --repo OWNER/REPO --interval 2m` reports PR, comment, review and CI changes as JSON lines. The first poll establishes a baseline.
- [PR event dispatch](docs/TRIAGE_SWEEP.md#pr-event-dispatch-optional-preview-first): `temper vcto pr-dispatch` previews jobs when the checkpoint changes. The supplied service never starts an agent. Launching a worker requires an explicit policy and `--apply`. Its service template also passes `--refresh-quota` for a bounded best-effort Hermes cache refresh before evaluating jobs. For opt-in autonomous reviews, install `deploy/systemd/temper-pr-review.{service,path}` with an operator-owned policy; see [policy-controlled PR review](docs/TRIAGE_SWEEP.md#policy-controlled-pr-review-consumer-opt-in). The `classify` route fetches only referenced comment IDs into the isolated worktree (`pr-comments.json`) and writes a report; it never posts replies. The `investigate` route reads failing check/status details, annotations, and bounded redacted log excerpts into `pr-checks.json` and writes a diagnosis; it never reruns CI or touches the PR branch. The `remediate` route makes local edits only inside an isolated worktree and verifies the report, changed files, base checkout, and pinned head; it never commits, pushes, comments, or merges. The `reconcile` route verifies a merged PR and produces a read-only Linear acceptance evidence report without closing issues.
- [Worker health refresh](docs/TRIAGE_SWEEP.md#worker-health-refresh-optional): `temper vcto workers health --once` probes CLI presence/auth and atomically refreshes the inventory only when every worker is ready. Optional timer: `deploy/systemd/temper-worker-health.timer`.

Check `~/.config/temper/temper.yaml`, `~/.config/systemd/user/temper-conductor.*` and `systemctl --user list-timers`.

In repo detail, **Triage issue** shells
`temper vcto triage` (preview/apply), and **Publish PR** shells
`temper vcto publish` after a successful assign launch — then **handoff** can
apply from the same form. **All repositories** is a fleet summary with per-repo
cards; pick a repository for PR controls, linked issue lists, and assign. With
a single enrolled repo, the app opens in that repo's detail view unless you
chose All repositories explicitly. The repository filter uses
candidate PR links for issue lists; unlinked issues are visible only under
**All repositories**. Source observations older than 15 minutes are marked
stale. Operator panels shell the `temper` CLI; they do not embed providers.

#### Desktop + GitHub (observe-only)

One-time: `temper vcto linear connect --profile work`, `gh auth` for
`Vala-Claims/temper`, and enroll your Linear team UUID. Optional
`vcto.default_repo: Vala-Claims/temper` in `~/.config/temper/temper.yaml`.

Refresh the home snapshot (launchd/cron friendly):

```bash
mkdir -p ~/.config/temper/vcto
temper vcto sync --profile work --linear-team YOUR_LINEAR_TEAM_UUID \
  --repo Vala-Claims/temper \
  --workers "$HOME/.config/temper/vcto/workers.json" \
  --checkout /path/to/temper \
  --db "$HOME/.config/temper/vcto/vcto.db" \
  --operations --watch-state "$HOME/.config/temper/vcto/pr-watch.json" \
  --output "$HOME/.config/temper/vcto/dashboard-snapshot.json"
```

Inspect live occupancy without a full sync:

```bash
temper vcto workers probe --checkout /path/to/temper \
  --workers "$HOME/.config/temper/vcto/workers.json"
```

Shadow-compare counts against GitHub and Linear before enabling any `--apply`
write path. See [docs/VCTO_ROLLOUT.md](docs/VCTO_ROLLOUT.md).

Run the dashboard model tests with `swift test --package-path desktop/Core`.
Set `TEMPER_BIN` when developing against a local `go build` binary.

### Keys

Command prefix is **ctrl+b** (tmux-style). Letters in the goal prompt always type. After ctrl+b: `s` status · `?` help · `e` last progress/loop · `j`/`k` scroll · `g`/`G` top/bottom · `n` new goal · `q` quit · `esc` cancel prefix. `ctrl+c` cancels immediately. Log/io panes follow new output; **↑↓** / **pgup/pgdn** / mouse wheel scroll, **end** (or **G** while a run is live) jumps to latest. After a run completes, type a follow-up and press enter; **ctrl+b n** starts a new goal.

## Config

Later wins:

1. defaults
2. `$XDG_CONFIG_HOME/temper/temper.yaml` or `~/.config/temper/temper.yaml`, plus `~/.temper.yaml`
3. `./temper.yaml` or `./.temper/config.yaml`
4. `TEMPER_*`, `OLLAMA_API_KEY`, `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`
5. `--plain --config --agent --provider --model`

Startup probes providers and prefers **Ollama Cloud** (if `OLLAMA_API_KEY` or config key), then local Ollama (`:11434`), then other keys. oMLX/`OPENAI_API_KEY` is never required. TUI lists models; `--plain` prints discovery and requires `--model`.

See [`examples/temper.yaml`](examples/temper.yaml). Data dir: `.temper/` in the target repo (`temper.db`, `worktrees/`, `artifacts/`).

## Providers

OpenAI-compatible (OpenAI, oMLX `localhost:8000`), Ollama `/api/chat`, Anthropic Messages, Gemini `generateContent`.

External agents wired today: **native**, **Hermes**, **Cursor**, **OpenCode**, **Muse**, **Goose**, **Claude Code**, **Codex**. Plain `temper` scans live Cursor/Hermes/OpenCode/Muse/Goose/Claude/Codex sessions and offers a multi-select attach picker (space/enter/all); `temper opencode` (etc.) scopes to that agent.

Resume a supervised run after Temper restarts with `temper continue <run-id>`. While an external agent is busy, TUI follow-ups are queued and injected at the next turn boundary. Recovery can hand off via `switch_agent`.

## Reflex judge

Heuristics are primary. A local SLM is invoked **only** when the assessment is `Uncertain` (or semantic-stagnation).

Default: Liquid LFM2.5 2.6B `Q4_K_M` (~1.67GB) via Ollama (`oamazonasgabriel/lfm2.5-2.6b:q4_k_m-8gbGPU`), else llama.cpp OpenAI-compat. Missing model → heuristics only. Weights are not vendored.

The optional judge weights have their own LFM Open License v1.0. Its terms do not grant commercial rights to Temper.

```bash
# Ollama (default; auto_pull will do this)
ollama pull oamazonasgabriel/lfm2.5-2.6b:q4_k_m-8gbGPU

# optional llama.cpp
llama-server -hf LiquidAI/LFM2.5-2.6B-GGUF:Q4_K_M
```

## Docs

- [User guide](docs/USER_GUIDE.md)
- [Headless triage](docs/TRIAGE_SWEEP.md)
- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)
- [`docs/REFLEX.md`](docs/REFLEX.md)
- [`docs/EVENT_MODEL.md`](docs/EVENT_MODEL.md)
- [`docs/ROADMAP.md`](docs/ROADMAP.md)

Site: [temper.baby](https://temper.baby)

## License

This version of Temper is source-available under the [PolyForm Noncommercial License 1.0.0](LICENSE).
You can run and modify it for permitted noncommercial purposes, such as personal study and hobby projects.
The license also lists qualifying organizations and redistribution requirements.

For commercial use, [join the Hosted Temper waitlist](https://temper.baby/hosted/)
or [contact Vala, Inc. about commercial self-hosting](mailto:engineering@valaclaims.com?subject=Temper%20commercial%20licensing).
A hosted subscription does not grant a commercial license to self-host this code.

Earlier versions distributed under Apache-2.0 retain those terms. Third-party components and model weights remain subject to their own licenses.