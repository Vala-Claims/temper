# Triage sweep

The triage sweep is the headless extension of `temper vcto triage`: instead of one
explicitly routed issue, a pass considers **up to 25 active Triage issues** across
the enrolled teams (including blocked candidates), routes each to its repository and owner, drafts
missing acceptance criteria with the configured enrichment model, and — only under
`--apply` — performs the guarded write chain (claim → preflight revision check →
`save_issue` → read-back verify).

Preview does not write to Linear, but can send issue titles and descriptions to the configured enrichment model. Estimates come from route or default settings, not from the model. An unset estimate is omitted. **Sweeps preserve Linear priority** by omitting it from both the plan and the update. The separate single-ticket command `temper vcto triage ISSUE` still proposes Urgent.

## Configuration

The sweep is off everywhere until a `vcto.triage` section exists:

```yaml
vcto:
  linear_teams:
    - 00000000-0000-4000-8000-000000000983
  triage:
    # Linear user UUID new tickets are assigned to unless a route overrides it.
    default_owner: 00000000-0000-4000-8000-000000001129
    # Fibonacci points; most tickets land at 1-2. Valid: 1, 2, 3, 5.
    default_estimate: 1
    default_repo: example/project
    # Route by project (name or ID) or label; first match wins. The repo is
    # always declared here — the sweep never guesses one.
    routes:
      - repo: example/project
        project: Example
      - repo: org/other
        label: infra
        owner: 00000000-0000-4000-8000-000000001556
        estimate: 3
    # Missing acceptance criteria are drafted by an OpenAI-compatible model.
    enricher:
      url: https://model.example.org/v1
      model: qwen4-35b-a3b
```

Invalid settings (`default_estimate: 4`, a catch-all route with neither project nor
label, malformed owner UUIDs) are rejected up front, never silently rounded.

## Commands

Preview (read-only, JSON plan with routing, enrichment, and blockers):

```bash
temper vcto triage sweep
```

Apply (guarded writes for every unblocked candidate):

```bash
temper vcto triage sweep --apply
```

As a conductor stage (the headless loop for an always-on host; `triage=N` appears
in the summary line when the stage is enabled):

```bash
temper vcto conductor --linear-team TEAM_UUID --triage --interval 1h
# writes on, together with the review scheduler:
temper vcto conductor --linear-team TEAM_UUID --triage --apply --interval 1h \
  --channel C123 --reviewer U456
```

An issue moves to Todo only when all its gates pass: it is still active in Triage,
a configured route or `default_repo` names its repository and owner, its blocking
relations are verifiable and empty, the team has one unstarted Todo state and one
active cycle, and its acceptance criteria exist. Criteria are either already present
or drafted by the enricher; when the enricher is down the ticket is reported blocked
(`enrichment unavailable: ...`), never written half-formed.

## Write safety

Each applied issue follows the same contract as `temper vcto triage ISSUE --apply`:

1. A claim is journalled in the selected `--db` (default `.temper/vcto.db`) keyed by the issue UUID plus its exact
   revision. An unchanged revision cannot be re-attempted: inspect Linear, then let
   a new revision re-open the key.
2. A preflight re-read confirms `updatedAt` (and the routing inputs) are unchanged —
   this detects edits before preflight but cannot prevent a race between the read and save.
3. `save_issue` carries assignee, Todo state, cycle, optional estimate, and (when
   enriching) the full updated description in one atomic save.
4. Verification is by read-back through the same session; an unverifiable write
   leaves its claim in the ledger for operator inspection.

## Running it on an always-on host (runner)

Use the same Linux user for setup and the timer. Install Node.js with `npx` for `mcp-remote@0.16.6`. From a Temper checkout on a Mac, build with `GOOS=linux GOARCH=arm64 go build -o temper-linux-arm64 ./cmd/temper`. Install that binary as `~/.local/bin/temper` on the Debian ARM64 host. Or use the setup helper:

```bash
temper vcto setup --team TEAM_UUID --owner USER_UUID --repo example/project \
  --profile work --db "$HOME/.config/temper/vcto/vcto.db" \
  --enricher-url https://model.example.org/v1 --enricher-model qwen4-35b-a3b \
  --install-systemd --dry-run   # preview merged temper.yaml
temper vcto setup --team TEAM_UUID --owner USER_UUID --repo example/project \
  --profile work --db "$HOME/.config/temper/vcto/vcto.db" \
  --enricher-url https://model.example.org/v1 --enricher-model qwen4-35b-a3b \
  --install-systemd --install-harnesses   # also check cloud launchers (omp/opencode/cursor/Muse/codex)
```

The user timer owns the 30-minute schedule (`OnCalendar=*:00/30`). Its oneshot service must use `--once`, not `--interval`. The examples use the Linear OAuth profile `work` (default: `default`) and a shared ledger. Use the same profile and ledger on every setup run. `--dry-run` prints the service without installing it. Each pass observes GitHub, previews triage and reports a review provider; it does not launch a reviewer, post a review, merge or update Linear.

```
temper vcto conductor --triage --review --once --profile work --repo example/project \
  --config "$HOME/.config/temper/temper.yaml" --db "$HOME/.config/temper/vcto/vcto.db"
```

For `conductor --review`, Temper compares each provider's lowest remaining percentage across valid quota windows. It selects the highest value above 5%. The default order (Ollama Cloud, OpenAI/Codex, Cursor, Claude) breaks ties; change it with `--review-provider-order`. If no provider qualifies, the conductor reports Spark as the fallback. This is separate from `pr-dispatch`, which evaluates individual workers and capacity. On runner:

- **DGX Spark** provides criteria enrichment and review fallback. Its OpenAI-compatible endpoint and model are separate setup options.
- **runner never runs local models** — dispatch is to remote providers above (ollama-cloud/openai/cursor/claude/spark).
- **Cloud launchers live on runner** — `omp`, `opencode`, `cursor` (grok build), `Muse`, `codex` are thin harnesses that call cloud models (no local inference). Install or check them with `deploy/install-harnesses.sh` or `temper vcto setup --install-harnesses` (reports `omp: missing — go install ...` etc.); `temper doctor` warns when all are missing.
- Local **Sync remains primary** (`temper vcto sync`); the dashboard's remote fetch is read-only and never writes.
- **One writer per team**: do not run overlapping conductor + triage timers on the same team without a shared `--db`.

Save the configuration above in `~/.config/temper/temper.yaml`, replacing example UUIDs, repository and model endpoint. Or rely on `vcto setup` to write it. The examples below use the profile `work` and the teams from `vcto.linear_teams`. Complete OAuth interactively before starting an unattended job. Verify the workspace and compare a preview with Linear:

```bash
mkdir -p ~/.config/temper/vcto ~/.config/systemd/user
~/.local/bin/temper vcto linear connect --profile work
~/.local/bin/temper vcto linear directory --profile work
~/.local/bin/temper vcto triage sweep --profile work --db "$HOME/.config/temper/vcto/vcto.db"
```

### Conductor timer

The setup helper installs `temper-conductor.service` and `temper-conductor.timer` (see `deploy/systemd/`). It runs every 30 minutes. Disable the legacy hourly timer for the same teams. Install the watcher, dispatch preview and quota drop-in separately if needed.

`~/.config/systemd/user/temper-conductor.service`:

```ini
[Unit]
Description=Temper conductor (30m, triage + review)
[Service]
Type=oneshot
UMask=0077
TimeoutStartSec=15min
ExecStart=%h/.local/bin/temper vcto conductor --triage --review --once --profile work --config %h/.config/temper/temper.yaml --db %h/.config/temper/vcto/vcto.db --repo example/project
```

`~/.config/systemd/user/temper-conductor.timer`:

```ini
[Unit]
Description=Run Temper conductor every 30m
[Timer]
OnCalendar=*:00/30
Persistent=true
[Install]
WantedBy=timers.target
```

```bash
systemctl --user daemon-reload
systemctl --user start temper-conductor.service
systemctl --user show temper-conductor.service -p Result -p ExecMainStatus -p ActiveState
# A successful oneshot is inactive with Result=success and ExecMainStatus=0.
journalctl _SYSTEMD_USER_UNIT=temper-conductor.service -n 20 --no-pager
systemctl --user enable --now temper-conductor.timer
systemctl --user list-timers temper-conductor.timer   # expect *:00/30
```

### Fast GitHub PR watch (optional)

Use `temper vcto watch-prs --repo OWNER/REPO --interval 2m` to observe PRs
without rerunning triage, refreshing quotas, or contacting a model. This is a
separate, read-only command. It does not trigger the conductor, dispatch agents,
reply, approve or merge. It requires a signed-in `gh` with read access to the
repository, reviews, checks and commit statuses on github.com. PR review and
merge inspection additionally requires **gh 2.47.0 or newer** for `gh api
--paginate --slurp`; older distribution packages may fail with `unknown flag:
--slurp`. Verify the `gh` selected by the service's `PATH`, not just an
interactive shell, with `gh api --help | grep -- --slurp`. Put a newer `gh` in
`~/.local/bin` ahead of `/usr/bin` if the distribution package is too old.

For a manual test, run this twice with the same scratch checkpoint:

```bash
temper vcto watch-prs --repo OWNER/REPO --once --state .temper/test-pr-watch.json
```

Each complete poll emits one JSON line with `repo`, `observed_at`, `open`,
`baseline` and `changes`. The first poll establishes a quiet baseline. Subsequent
polls identify PRs by `number` and `head`; object changes include the GitHub
node `id`. Types include `pr.opened`, `pr.closed`, `pr.merged`, `pr.reopened`,
`head.updated`, `draft.updated`, `comment.added`, `inline.updated`,
`thread.updated`, `review.added`, `check.updated` and `status.updated`.
`before` and `after` contain metadata, not discussion text. Titles are hashed.
The reader follows nested pagination and checks the final state of PRs that
leave the open list. It does not monitor discussions after closure. A PR opened
and closed between polls, or an intermediate state, can be missed.

Use one writer per checkpoint. The CLI defaults to `.temper/pr-watch/owner/repo.json`.
Successful changes replace a private checkpoint atomically. Failed reads do not
advance it; an interruption between output and replacement can replay changes.
Polls run serially with a two-minute request budget per pass and a delay after
completion (minimum 1m). On failure the delay doubles up to 15m, never below
the configured interval; `--once` instead exits nonzero.

Install separately from the conductor on a systemd user host. The example
unit targets `example/project`; adjust `TEMPER_PR_REPO` before starting on
other hosts. Use a fresh `--state` path if switching repositories. If you also
install dispatch, change the repository in **both** services and keep the
watcher and dispatcher `--state` paths and the path unit’s `PathChanged` identical.

```bash
install -Dm644 deploy/systemd/temper-pr-watch.service ~/.config/systemd/user/temper-pr-watch.service
systemctl --user daemon-reload
systemctl --user enable --now temper-pr-watch.service
journalctl _SYSTEMD_USER_UNIT=temper-pr-watch.service -o cat -f
```

To change the delay, `systemctl --user edit temper-pr-watch.service` and add:

```ini
[Service]
Environment=TEMPER_PR_INTERVAL=1m
```

Run `systemctl --user restart temper-pr-watch.service`. The service resumes
from `~/.config/temper/vcto/pr-watch.json`; do not use this path for manual
polls. To roll back, `systemctl --user disable --now temper-pr-watch.service`.
The conductor timer and its ledger are independent.

### PR event dispatch (optional, preview first)

The watcher stores proposed jobs in the same private checkpoint as its PR
snapshot. The separate `pr-dispatch` reader never modifies that file. A
systemd path unit watches for a checkpoint replacement, so idle polls do not
make model, Linear or worker calls. No agent runs in the supplied unit.

| Observation | Route | Result when explicitly enabled |
| --- | --- | --- |
| Open, reopen or mark ready | `review` | Independent review at the exact PR head |
| Push | `incremental` | Review previous head → current head |
| Changes requested | `remediate` | Prepare a local fix in an isolated worktree |
| Merge conflict (mergeStateStatus DIRTY) | `conflict` | Propose a conflict resolution in an isolated worktree |
| Failing check or commit status | `investigate` | Investigate CI without rerunning it |
| New conversation or inline comment | `classify` | Classify the new comments as a group |
| Merge | `reconcile` | Read `get_issue` for a unique issue ID on the branch, never close it |

Events for one PR and action in a poll share one job. A full review supersedes
an incremental review in the same batch. Jobs expire after 24 hours; superseded
heads, drafts, closed PRs and obsolete triggers are filtered. GitHub node IDs
and timestamps are retained instead of discussion bodies. The Linear profile
is separate from the optional Hermes `--quota-profile`. Without `--profile`, a
linked merge reports `linear_profile_required`. `needs_acceptance` is a
follow-up, not evidence of deployment or a request to close an issue.

Install alongside the watcher. Configure the example service's repo, checkout,
profile, `--workers`, `--state` and `--db` to match the host before enabling.
The conductor example uses Linear profile `work`; the dispatch unit ships with
`TEMPER_LINEAR_PROFILE=work`. Use the same authorized profile on both. The
checkout must be a Git repository root with an `origin` matching `--repo`.
Use a separate local ledger per host, shared by commands on that host.

```bash
install -Dm644 deploy/systemd/temper-pr-dispatch.{service,path} -t ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now temper-pr-dispatch.path
systemctl --user start temper-pr-dispatch.service
journalctl _SYSTEMD_USER_UNIT=temper-pr-dispatch.service -o cat -n 10
```

The path unit should be active; the successful oneshot exits. `--latest` previews
only the last changed batch. To inspect outstanding jobs after downtime or a
failed preview, omit `--latest`:

```bash
temper vcto pr-dispatch --repo example/project --checkout ~/p/project \
  --profile work --state ~/.config/temper/vcto/pr-watch.json \
  --workers ~/.config/temper/vcto/workers.json --db ~/.config/temper/vcto/vcto.db
```

A selected worker is a proposal, not a launch. Keep the operator inventory's
health, observation timestamp and capacity current; stale observations block
selection. `deploy/workers.example.json` is an example, not a health probe. Supply
`~/.config/temper/vcto/workers.json` with verified worker identities and current
observations. An observation expires at `observed_at + valid_for_seconds` (at
most 24 hours). Neither polling nor `workers probe` renews it. If all workers
are stale, the job stays `queued`; refresh the inventory from real health checks.
Cached Hermes quota, pauses, occupancy and held reservations count.
Metered workers take precedence over unmetered OMP/OpenCode fallback. A Spark
OMP worker requires `spark/MODEL`. The preview without a policy uses the PR
author login as a provisional builder; preview again with the actual mappings.

**Controlled execution:** keep an operator-owned JSON policy outside the
checkout, and pass `--policy FILE` for a scoped preview. Example shape:

```json
{
  "repo": "example/project",
  "routes": ["review", "incremental"],
  "not_before": "2030-01-01T00:00:00Z",
  "builders": {"trusted-login": "builder-identity"},
  "models": {"worker-id": "spark/approved-model"},
  "spark_origin": "https://spark.example.org",
  "max_concurrent": 1
}
```

Use the actual activation timestamp to exclude old jobs. Map lowercase trusted
GitHub logins to actual builder identities; do not enroll a shared login whose
builder cannot be established. Fork and unknown authors cannot launch. With
explicit approval, add `--apply --job JOB_ID` to launch that job, or `--apply`
without `--job` to consume at most one eligible job per invocation under the
policy. Do not combine `--apply` with `--latest`. A periodic consumer must run
separately from the watcher and use the same ledger. A failed launch with an
uncertain outcome holds its claim: inspect `temper vcto dispatch claims` before
using the existing resolution workflow. Never generate another ID for a retry.

The dispatcher reads cached Hermes quota. With `--refresh-quota` (enabled in
the checked-in `temper-pr-dispatch.service` template), it runs one best-effort
`hermes quota status --json --max-age 600` before evaluating jobs that need a
worker. The call is bounded to 45 seconds, discards all provider output, and a
failure emits only a generic warning without blocking or failing the pass. It
is skipped when the checkpoint has no eligible jobs, so idle watcher polls do
not probe providers. With a fresh cache Hermes returns without refreshing; with
a stale cache it refreshes once. Use `--quota-profile NAME` only for a separate
Hermes account; `--profile` remains Linear. Metered workers with stale quota are
still ineligible and eligible unmetered workers may still be selected.

The launcher fetches the PR, rechecks the head and starts a worktree at that
revision. Completion means the harness finished; check `report_status` for
[review evidence](#structured-review-reports). Worktrees and
prompt instructions are **not a sandbox**. Only use trusted sources and a
restricted runner with read-only remote access; treat comments and PR contents
as untrusted. There is no publishing, reply, merge or Linear write step.

### PR worker isolation

**Before upgrading an apply consumer**, pause new launches and let active jobs
finish. Update the operator-owned policy outside the checkout (including symlink
targets). Set `spark_origin` to the approved HTTPS origin **without** a trailing
slash, path, credentials, query or fragment. Replace the example hostname and
use the exact upstream model ID after `spark/`, not a local OMP alias. The
controller calls `/v1/chat/completions` on that origin. This first version
supports a keyless Spark endpoint on a trusted network, not subscription logins.

Only `omp` + `spark` is supported for autonomous `pr-dispatch --apply` jobs,
including build-role remediation. Enroll only that pairing in the apply policy.
A selected unsupported worker, missing origin, root execution or failed
Bubblewrap probe prevents launch before reservation. There is no unrestricted
fallback. A preview still shows routing eligibility, **not** proof the sandbox
can launch. Manual dispatch, PR polling and read-only reconciliation are unchanged.

Run as a non-root user on Linux with Debian-style ARM64 or AMD64 runtime paths,
`/usr/bin/bwrap`, unprivileged user namespaces, and a trusted standalone OMP
binary on the service PATH. The controller owns Git, worktrees, credentials,
quota and ledger. Inside the sandbox the worker gets:

- A private home and temporary directory, selected tools and runtime libraries,
  no host network, host database or agent sockets, and no inherited login state.
- Regular files from the pinned job checkout (no symlinks, `.git`, `.temper`,
  `.omp` or `.env` files). `temper-pr.diff` contains the merge-base diff for
  review/remediation or the exact previous-head delta for incremental review.
  Missing revisions fail rather than substituting another diff. For full and
  incremental reviews the controller embeds this complete diff in the prompt;
  repository context files and rules are disabled, and the worker gets only a
  report-write tool so it cannot wander across the source tree. Classification
  and investigation jobs likewise receive their bounded `pr-comments.json` or
  `pr-checks.json` input inline and get only the write tool; remediation and
  conflict work get read/edit/write plus grep/glob, never a shell.
- One private inference bridge. It accepts only text chat requests for the
  configured model, strips caller headers and blocks redirects. It never grants
  the worker general GitHub or network access.
- A writable `.temper-output/` directory. The controller imports only regular
  `temper-pr-report.md` and `temper-pr-report.json` (2 MiB each) into the job
  worktree. Full and incremental reviews require JSON. Only remediation
  can edit its private source copy; import is limited to 100 files and 32 MiB
  of new/changed contents. No host toolchains, package downloads or database
  access are supplied. Report unavailable tests instead of claiming they ran.

Verify on a disposable Linux fixture as the target user. The opt-in test uses a
local TLS stub, not Spark, GitHub or Linear. With `TEMPER_TEST_OMP` set it also
checks that the installed OMP can write and return a report:

```bash
TEMPER_TEST_BWRAP=1 TEMPER_TEST_OMP="$(command -v omp)" \
  go test -count=1 -v ./internal/prsandbox -run TestLinuxBoundary
```

Require a pass, not a skip. After approval, use one trusted canary job and
inspect its report and claim before resuming automatic consumption. To roll
back, stop `temper-pr-review.path` and keep preview running; do not switch to
an unsandboxed worker. Confirmed isolated failures release the job claim;
uncertain outcomes still require operator inspection. Host resource limits
and repository trust remain operator responsibilities.

A `remediate` or `conflict` run that changes no files fails, even if the worker
exits cleanly, as it does when it reaches its time limit. Any report it wrote is
still copied into the worktree.

When a sandboxed worker run fails, the last 8 MiB of its output is saved to
`.temper/pr-logs/<run-id>.log` in the checkout, readable only by the operator.
The first line records the elapsed time, the time limit and the cause. Only the
10 newest logs are kept. The output quotes untrusted pull request content, so
treat it as data. Successful runs keep no transcript.

### Policy-controlled PR review consumer (opt-in)

The preview path above never launches an agent. To enable the first autonomous
behavior, create an operator-owned policy outside the checkout and install the
separate review consumer. Keep `temper-pr-dispatch.path` active for previews.

```json
{
  "repo": "example/project",
  "routes": ["review", "incremental"],
  "not_before": "2026-12-17T00:00:00Z",
  "builders": {"trusted-login": "builder-identity"},
  "models": {"runner-omp": "spark/qwen4-35b-a3b"},
  "spark_origin": "https://spark.example.org",
  "max_concurrent": 1
}
```

Use the activation timestamp for `not_before` (or a later timestamp for
controlled pilots), map only trusted lowercase GitHub logins to real builder
identities, and list only explicitly approved worker/model pairs. `max_concurrent`
defaults to 1 and counts held PR dispatch claims in the shared ledger. Under
`--apply`, `review`, `incremental`, `classify`, `investigate`, `remediate` and
`conflict` routes are authorized; classify and investigate jobs only write
reports, and remediate and conflict only edit their isolated worktree with local
verification. Merge and Linear writes remain preview-only.
Fork and unknown authors, drafts, moved heads, paused workers, stale health
observations and exhausted/invalid quota do not launch; the decision JSON says
which gate applied.

```bash
install -d -m 700 "$HOME/.config/temper/vcto"
# Write the policy file with your approved logins/models first.
install -Dm644 deploy/systemd/temper-pr-review.{service,path} -t ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now temper-pr-review.path
```

Each checkpoint change triggers one invocation; it consumes at most one
eligible job. Its JSON includes the job identity and terminal `state`; a launch
adds `launch.run_id`. `report_path` and `report_present` describe Markdown only.

#### Structured review reports

For `review` and `incremental`, write `.temper-output/temper-pr-report.json`.
Markdown is optional. Use one UTF-8 JSON object with exactly the fields below.
Copy the first five values from the controller prompt for this run. Example:

```json
{
  "version": 1,
  "repo": "example/service",
  "pr": 42,
  "head": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "run_id": "00000000-0000-4000-8000-000000023541",
  "result": "findings",
  "findings": [
    {"severity": "high", "path": "server.go", "line": 42, "evidence": "The error branch dereferences a nil response."}
  ]
}
```

A clean review must explicitly set `"result": "no_findings"` and `"findings": []`.
Otherwise include 1–100 findings. Each requires `low`, `medium`, `high` or
`critical` severity and nonblank evidence (up to 4096 bytes). Use a regular
repo-relative file and an added line on the new side of `temper-pr.diff`,
not a context line. Incremental reviews use only the previous-head delta.

Check `report_status` independently of `state: completed`:

- `findings` or `no_findings`: the entire report matched this run, the pinned
  diff and a fresh GitHub target check. `accepted_report_path` points to the
  admitted JSON in the durable report store; `finding_count` is zero only for
  `no_findings`.
- `missing`: no JSON file, even if Markdown exists.
- `invalid`: unsafe, oversized, malformed or mismatched evidence, any bad
  location, or a changed or unverifiable target. `report_reason` explains
  rejections without printing worker content. Neither rejection returns an
  accepted path or count. An absent status is not a clean review either.

Validation does not prove the findings are correct. It does not post a review,
change an issue or approve a merge. Findings whose location is not on an added
diff line are dropped individually so one bad location does not discard valid
findings; the repaired report is re-admitted under the same identity. If no
valid findings remain, one bounded worker retry is attempted with a repair
prompt, and a still-invalid report remains blocked/escalated for inspection.

Admission copies the JSON and any optional Markdown into a content-addressed
store named by the raw SHA-256 digest, with a `0700` directory and `0600`
regular files. With a custom `--db`, the store is `reports/` beside that
ledger. With the historical relative default `.temper/vcto.db`, it is
`${XDG_STATE_HOME}/temper/vcto/reports`, or
`~/.local/state/temper/vcto/reports` when `XDG_STATE_HOME` is unset. The store
must resolve outside every Git repository and worktree. After admission, merge,
publication and recheck readers use only this durable copy; pruning the job
worktree does not remove or invalidate review evidence.

#### Publish one inline finding (separate opt-in)

`pr-dispatch` never posts review comments. For new `findings` runs, the
controller records the validated report digest, identity, durable path, base
and author in the private dispatch ledger. Keep that ledger and its sibling
report store together when backing up or restoring state. Old reports without
a controller receipt cannot be published by pointing at a file.

Create a **separate**, operator-owned `0600` policy outside the checkout, e.g.
`~/.config/temper/vcto/pr-publish.json`. Use the exact repository, lowercase
trusted PR author logins and the controller's authenticated GitHub login:

```json
{"repo":"example/service","authors":["trusted-builder"],"publisher":"review-publisher","allow_inline":true}
```

Preview on the controller, using `launch.run_id` from the accepted review:

```bash
temper vcto pr-publish --repo example/service --checkout "$PWD" \
  --db .temper/vcto.db --run-id "$RUN_ID" \
  --policy ~/.config/temper/vcto/pr-publish.json
```

Inspect the exact `body`, `path`, `line`, `side` and `commit_id` in each
comment. **Preview includes worker text; keep it private and check for sensitive
content.** Only after operator approval, repeat with `--apply --expected-head
"$HEAD_SHA" --finding "$FINDING_ID"` using the preview's `head` and one
`finding_id`. Both modes recheck the account, open non-draft same-repo PR,
author, base, head and added lines in the full PR diff (even for incremental
reviews). GitHub cannot atomically compare the current head and post; the
request pins the previewed commit. Repository and factory pauses block publication.

A single shared ledger deduplicates identical comments on the same PR head
across runs. `already_published` returns the verified GitHub comment ID.
A rejected POST, timeout or mismatched read-back leaves `verification_required`:
inspect GitHub and the `inline:` claim in `action_journal`, never clear the
ledger to force a retry. Remove the grant to stop future publication. This
command does not approve, merge, reply to a thread or resolve it.

#### Comment classification

For a `classify` job, `temper vcto pr-dispatch` fetches only the GitHub node IDs
listed in that job's `sources` (`comment:*`, `inline:*`) at dispatch time. It
bounds the batch to 50 comments and 8 KiB per comment (128 KiB total), uses
read-only `gh api graphql`, and never stores bodies, author logins or URLs in
`pr-watch.json`, decision JSON or logs. The bounded, author-free payload is
written as `pr-comments.json` (mode 0600), then included inline in the isolated
worker prompt; the worker gets only the write tool. Comment text is treated as
untrusted data and may not instruct the worker. A missing, malformed or
unavailable comment fails the job before launch and leaves no partial report;
edited or deleted comments outside the triggering IDs are not considered.

The worker must write `.temper-output/temper-pr-report.json` — a v1 object with
the run identity (`version`, `repo`, `pr`, `head`, `run_id`) and
`"classifications": [{"node_id","classification","reason"}]`. `classification`
is `actionable`, `question`, `approval` or `ambiguous`; every input `node_id`
must appear exactly once, no extra or duplicate IDs, with a nonblank reason up
to 4096 bytes. `report_status` is `classified` only when identity, JSON shape,
the complete comment set and a fresh PR/source check all pass;
`accepted_report_path` and `report_item_count` are then populated. Missing or
invalid reports never return an accepted path/count; rejection does not rewrite
a completed process state. Markdown is optional. Replies, reactions, thread
resolution and code changes remain disabled. On runner this route remains
preview-only until an operator adds `classify` to the policy.

#### CI failure investigation

For an `investigate` job, `temper vcto pr-dispatch` resolves only the failing
`check:*` and `status:*` sources at the exact PR head. Check runs are read via
read-only GraphQL plus `gh api repos/.../check-runs/{id}` and its annotations;
for Actions workflow jobs it reads a bounded `gh run view --job ... --log-failed`
excerpt (32 KiB cap, 20 contexts max). The payload is written as
`pr-checks.json` (mode 0600) and included inline in the isolated worker prompt;
the worker gets only the write tool. It includes context name,
status/conclusion, failing step names, redacted error excerpts, output summary
and annotations, plus explicit limitations when logs are missing, expired,
truncated, permission-denied or not an Actions job. Legacy commit statuses are
marked `not_applicable` with a limitation instead of guessing. Tokens and
env-like secret assignments are redacted before writing; no secret values are
stored in the checkpoint, decision JSON or logs.

The worker must write `.temper-output/temper-pr-report.json` — a v1 object with
the run identity and `"diagnoses": [{"node_id","likely_cause","evidence"}]`.
Every input check or status `node_id` must appear exactly once, no extra or
duplicate IDs; cause and evidence must be nonblank (up to 4096 bytes each), with
unavailable logs/annotations stated explicitly. `report_status` is
`investigated` only after identity, exact check-set, schema and a fresh
PR/source check pass; `accepted_report_path` and `report_item_count` are then
populated. It never reruns workflows, retries jobs, posts comments, modifies
code or touches the PR branch. On runner this route remains preview-only until an
operator adds `investigate` to the policy.

#### Operator-approved classify/investigate canary and rollback

No live route is enabled by code changes. To pilot on runner after approval:

1. Drain active reviews, back up `~/.config/temper/vcto/pr-review-policy.json`
   (0600), and add `classify` and/or `investigate` to `routes` while keeping the
   existing `review`, `incremental`, `conflict` routes. Do not change the
   `spark_origin`, worker model, builders or `max_concurrent`.
2. Run `temper vcto pr-dispatch` **without** `--apply` for the repo/state/workers/
   ledger/policy and confirm the selected preview job has a trusted author,
   current head, no pause, fresh quota and available capacity.
3. Canary one job explicitly with `--apply --job JOB_ID`. Check the decision
   JSON: `state: completed`, `report_status: classified` (or `investigated`),
   `report_item_count`, and `accepted_report_path`; inspect the report only in
   the isolated worktree. Confirm GitHub comments/reviews/checks and Linear were
   not modified. A duplicate/repeated event still maps to the same coalesced
   job; a moved head becomes superseded rather than launching.
4. Roll back by removing `classify` and `investigate` from the policy routes
   (the policy is read on every invocation; no service restart needed), or stop
   `temper-pr-review.path` if immediate quiescence is required. Keep the
   review/incremental/conflict routes intact; any already-reserved claim stays
   auditable and is not retried automatically.

Fixtures to replay before a canary live in `internal/vcto` (`TestPRRouteCoalescesDuplicateEvents`,
`TestValidateAuxReports`, `TestPRDispatchClassify`, `TestPRDispatchInvestigate`)
and `internal/prsandbox` (`TestWorkerTools`); they use read-only fake `gh`/model
fixtures and assert no comment/check content leaks into decision output.

#### Review-comment remediation and thread resolution

`temper vcto pr-comment-fix` handles one actionable review comment/suggestion
end to end, without posting a "working on it" comment (which would re-trigger
classify). Create an operator-owned `0600` policy outside the checkout:

```json
{"repo":"example/service","authors":["trusted-builder"],"branches":["dev/demo-fix"],
 "allow_fix":true,"allow_resolve":true,"model":"spark/qwen4-35b-a3b",
 "spark_origin":"https://spark.example.org","verify":"grep -Fxq fixed path/to/file","worker":"runner-omp"}
```

Preview with `--pr N --comment <review-comment-node-id>`; preview is read-only.
With `--apply` the controller reacts 👀 on the comment, launches one isolated
OMP worker (read/edit/write/grep/glob, auto-approve, 15m max-time) in a fresh
detached worktree, requires a Markdown report, and rejects changes outside the
comment's path. It runs the policy `verify` check, writes push-eligible
remediation evidence, pushes only through the existing fast-forward `pr-push`
gate, and resolves the review thread via GraphQL only after the pushed SHA is
verified. Verification/push failures leave the thread unresolved; the command
never posts a reply or code suggestion comment.

Set `"wait_for_ci":true` (optional `"ci_timeout_minutes"`, default 10) to also
gate resolution on CI: after the push, the controller polls the pushed head's
check rollup and resolves the thread only when every check concludes
successfully (skipped/neutral count as green). Red checks, a timeout, or the
head moving past the pushed SHA leave the thread unresolved with report state
`pushed_unresolved` and the CI outcome in the report's `ci` field. The keys are
optional: policy files written before they existed still decode with the gate
off.

For unattended scanning, the policy may list approved `commenters` (for example
`github-code-quality[bot]`) and use `"branches":["*"]` (the actual PR branch is
still passed to the push gate, which rejects default and protected branches).
`temper vcto pr-comment-fix --open --apply` scans open PRs and processes the
first unresolved non-outdated comment authored by an allowed commenter; run it
on a timer (5-minute cadence) after previewing once.

#### Isolated-worktree remediation

For a `remediate` job, the dispatcher launches an independent worker at the live
PR head in a clean worktree, using the PR author's trusted builder mapping. The
controller supplies current change-request review bodies in `pr-comments.json`
without giving the worker GitHub access. Missing current review sources result
in `needs_input`. The worker is asked to make the smallest local change satisfying the active change
requests, run focused tests, and write `temper-pr-report.md` with changed files,
test commands/results, risks and unresolved feedback. After the worker exits,
Temper verifies that the worktree head is still the pinned PR head, the base
operator checkout is unchanged, there are no Git conflict entries, at most 100
files changed, at least one source change was produced, and the report exists
and is non-empty. The decision records `changed_files`, `remediation_outcome`
(`completed`, `needs_input` or `failed`) and `remediation_reason`. No commit,
push, PR comment, review submission, merge, Linear write or publish handoff is
performed. Worktrees and prompts are not security sandboxes; only enable this
route for trusted PRs and on a restricted runner. On runner this route remains
preview-only until an operator adds `remediate` to the policy.

##### Binding one remediation to an accepted finding

Without an explicit binding, an applied `remediate` job returns `needs_input`
and launches nothing. To authorize one fix, add a `remediation` block to the
operator-owned apply policy:

```json
{"repo":"example/service","routes":["remediate"],
 "remediation":{"job":"pr-<id-from-preview>","review_run":"<launch.run_id of an accepted findings run>",
   "finding_id":"<finding_id from that run's decision>","verify":"grep -Fxq 'fixed value' internal/x.go"}}
```

Temper rejects the launch unless, at the pinned head and base: the job still
has exactly one current, unambiguous change request (never an approved PR), a
controller-admitted review run from the last 24 hours matches the same PR,
head, base and author, the named `finding_id` resolves to exactly one finding
on an added line of the PR diff, and the fixer worker is not the reviewer
under a second worker ID (the reviewer is excluded from selection). The worker
receives only that one finding in `pr-comments.json`.

After the worktree checks pass, the controller — never the worker — exports the
exact diff for the finding's path and runs the policy's `verify` script inside
a fresh Bubblewrap namespace with a read-only staged copy (`prsandbox.Verify`,
Linux only): no worker runtime, no inference socket, no network, no Git
history, no environment variables, and only a fixed set of read-only tools
(`bash`, `grep`, `sed`, `find`, ...). The decision gains a `verification`
object with `state` (`passed`, `failed`, `cancelled`, `superseded`, `not_run`),
`reviewer`, `fixer`, the patch and check digests, and `eligible_for_push`.
`eligible_for_push` is true only when the isolated check passed **and** the PR
target, request and patch are unchanged after the check; a failed check,
unexpected extra edits, an empty patch, cancellation or a moved head all stay
ineligible. The patch (`fix.patch`), the bounded redacted check output and the
verification record are retained under the ledger directory, outside the
worktree. Nothing is pushed; eligibility is evidence for a later,
separately-authorized update, not permission.

##### Auto-bound remediation mode

For repeated change requests, an operator can opt into automatic binding instead
of naming one job/review/finding each time:

```json
{"repo":"example/service","routes":["review","incremental","conflict","remediate","classify","investigate"],
 "builders":{"trusted-builder":"builder-identity"},
 "models":{"runner-omp":"spark/qwen4-35b-a3b"},
 "remediation":{"mode":"auto","verify":"grep -Fxq 'fixed value' path/to/file"}}
```

In `mode: "auto"`, `job`, `review_run` and `finding_id` are omitted. The
dispatcher still requires one current unambiguous change request, then uses the
latest accepted review admission for that PR only when it matches the current
head, base, author and is under 24 hours old. It selects the highest-severity
finding on an added line of the PR diff deterministically (severity, path, line,
evidence), excludes the reviewer worker, keeps the cycle limit/escalation guard,
runs the existing isolated-worktree checks and retains verification evidence.
`verify` is optional in auto mode: when omitted, a completed remediation records
`verification.state: "not_run"` and `eligible_for_push: false`; it never becomes
push-eligible without a passed isolated check. Roll back by removing `remediate`
from policy `routes` (read on each invocation) or stopping
`temper-pr-review.path`; no service restart is needed.

##### Pushing the verified fix (separate opt-in)

`pr-push` is the gate between a verified local fix and the PR branch. It is a
manual, controller-run command — `pr-dispatch` never pushes. Create another
`0600` operator policy outside the checkout, e.g.
`~/.config/temper/vcto/pr-push.json`:

```json
{"repo":"example/service","authors":["trusted-builder"],
 "branches":["dev/demo-1234-fix-the-thing"],"allow_push":true}
```

Preview with the `verification.json` a verified remediation retained under the
ledger directory (and the PR that carries the branch):

```bash
temper vcto pr-push --repo example/service --pr 42 --checkout "$PWD" \\
  --db .temper/vcto.db --evidence /path/remediation-XXX/verification.json \\
  --policy ~/.config/temper/vcto/pr-push.json
```

The preview shows the target branch, the push remote, the pinned head, the
patch and check digests and the verification outcome, and never touches remote
refs. Only after operator approval, repeat with
`--apply --branch "$BRANCH_FROM_PREVIEW"`. The apply re-validates everything
and additionally refuses: cross-repository (fork) heads, PR authors outside the
policy, branches outside the exact allowlist, the repository's default branch,
GitHub-protected branches, a PR head that moved past the evidence, a record
that is not `passed` with `eligible_for_push`, and a patch whose digest no
longer matches the retained artifact.

The controller then stages the exact diff as one commit on top of the pinned
head in a throwaway worktree (using the checkout's own identity and signing
config; the message names the finding, review run, fixer, reviewer and patch
digest) and pushes a **fast-forward only** update — no force, no protection
bypass, no merge. It verifies the exact remote SHA by `ls-remote`, journals
the receipt in the shared ledger (`already_pushed` on replay), and holds the
claim on any uncertain outcome (rejected push, failed read-back) — inspect the
remote and the `push:` claim in `action_journal`; never clear the ledger to
retry. Conflict resolution produces merge commits, which are not
fast-forwards, and therefore needs its own separately scoped guard rather than
this one.

##### Re-review continuity (recheck)

An `incremental` job whose PR has **prior accepted findings** — a
controller-admitted `findings` run at exactly the previous head — becomes a
`recheck`: the dispatcher gives an independent reviewer both the prior
findings (`pr-findings.json`, bounded) and the delta diff, and the report
contract requires one resolution per prior finding
(`resolved`, `unresolved`, `regressed` or `unverifiable`, each with specific
evidence — never a guess) plus any new findings on the delta. The decision
records `action: "recheck"`, `report_status: "rechecked"`, per-finding
`resolutions` and the new findings' `finding_ids`; new findings are admitted
so the *next* push correlates against them.

Guards:
- **Skipped pushes and missing reviews:** when `review` is allowed, a delta
  without an accepted baseline at the previous head becomes a full review
  against the merge base. With only `incremental` allowed, stale findings
  still return `needs_input`. A valid previous-head review keeps the normal
  delta or recheck path.
- **Recovery:** a scan without `--latest` also proposes a full review for an
  open, non-draft head without a review job or accepted evidence. It uses the
  checkpoint observation time, not the dispatch clock. Preview and apply use
  the same per-head job ID as an ordinary full review, so a held or completed
  claim prevents duplicate launches. The watcher remains the only checkpoint
  writer. Only accepted findings can feed subsequent auto remediation.
- **Self-review:** the builder is excluded by review-role gating, and the last
  remediation **fixer** is excluded from full reviews and rechecks, so a worker
  never re-reviews their own fix. Replayed jobs stay `already_reserved`
  across restarts (the ledger is the state).
- **Bounded cycles:** every completed remediation consumes one cycle for that
  PR (ledger record). The policy `max_cycles` (default 3, range 1-10) bounds
  the loop: a recheck that still shows unresolved or regressed findings at the
  limit sets `state: "escalated"` and pauses further remediation for that PR
  until the operator runs `temper vcto pr-cycles --repo OWNER/REPO --pr N
  [--reset]` — read-only shows the cycle record, `--reset` clears the pause
  after inspection. Conflict-resolution pushes flow through the same recheck
  (they are head updates too); their branch-update guard remains separately scoped.

Out of scope: no automatic thread resolution, GitHub approvals or merges.

##### Policy-gated merge (separate opt-in)

`pr-merge` composes the existing GitHub review gate with a repository opt-in,
controller-admitted independent review evidence, an unpaused ledger and an
exact head SHA. It defaults to preview and never passes `--admin` by default.
Create a `0600` operator policy outside any checkout, e.g.
`~/.config/temper/vcto/pr-merge.json`:

```json
{"repo":"example/service","branches":["main"],"allow_merge":true}
```

An explicit `"allow_admin_override": true` opts into the operator override:
Temper may pass `gh pr merge --admin --squash --match-head-commit` only when the
PR is mergeable without conflicts, all required checks passed, at least one
non-author review exists at the current head (COMMENTED or APPROVED), and no
unresolved CHANGES_REQUESTED review remains. Missing/stale independent Temper
review evidence is waived in this mode; check failures, conflicts, unresolved
change requests, base/head mismatches, and repository pauses still block.

An explicit `"allow_stale_review_dismissal": true` reconciles a
`CHANGES_REQUESTED` review left on an older commit (GitHub only auto-dismisses
stale approvals, not change requests). On `--apply`, when the PR is mergeable
and green, has a qualifying current-head approval, and has no current-head
change request, Temper calls GraphQL `dismissPullRequestReview` with an audit
message and re-inspects before merging. Current-head change requests are never
dismissed; preview reports stale reviews without mutating GitHub.

Preview (no write, no merge call):

```bash
temper vcto pr-merge --repo example/service --pr 42 --head "$HEAD_SHA" \\
  --db ~/.config/temper/vcto/vcto.db \\
  --policy ~/.config/temper/vcto/pr-merge.json
```

The report shows the composed gate: GitHub readiness (`ready`, blockers, current
head approvals), the base branch against the exact allowlist, any repository
pause, and the independent review evidence (`independent_review`: `clean`,
`findings`, `stale`, `missing` or `unavailable` with the reviewer). Evidence is
the newest
controller-admitted review or recheck outcome for the PR: review and recheck
runs now journal clean (`no_findings`) outcomes too, so a clean independent
review at the exact head is positive evidence. Anything less — findings still
unresolved, evidence at another head, no admitted review, no named reviewer —
fails closed.

Only after operator approval, repeat with `--apply`. Apply re-verifies pause
and evidence immediately before claiming, then runs the existing protected
squash merge pinned to the exact head (`--match-head-commit`; no `--admin`
unless `allow_admin_override` is enabled and the override conditions hold) and
verifies the merged state and merge commit SHA. The outcome is
audited in the ledger; a replay reports `already_merged` with the receipt, and
an unverified merge (refused, timed out, unreadable result) holds its claim —
inspect the PR and the ledger, never blind-retry. No admin override, no
weakened branch protection, no automatic Linear closure (merged-close is the separate, evidence-bound path).

#### Automatic merge scan

`temper vcto pr-merge --open` lists the repository's open pull requests and runs
each one at its current exact head through the same policy/review/evidence gate.
Preview is read-only. `--open --apply` skips blocked PRs and attempts at most
one ready PR per pass, even if GitHub times out. The scan still reports per-PR
errors and marks later ready PRs `deferred` for the next pass. Immediately
before sending the pinned merge, Temper checks active `main` runs by status
and refreshes recent runs. A pending or running deploy, unavailable status,
or incomplete active-run listing blocks the write, even with admin override.
A deployment that has been queued or running for more than two hours is
abandoned rather than in progress, and never blocks a merge.

If the current head's admitted report is missing, unsafe or corrupt in the
durable store, preview reports `independent_review: "unavailable"` and
`review_recovery: "required"` without writing. `--open --apply` instead records
one bounded fresh-review request for that head and reports its stable job ID in
`review_recovery`. The next `pr-dispatch` pass whose policy allows `review`
synthesizes that full-review job even when the watch checkpoint has no new
event; it does not write the checkpoint. Repeated merge scans reuse the same
request and job ID. After the recovery attempt, another lost or corrupt report
at the same head remains blocked for operator inspection rather than starting
an unbounded review loop. Legacy ledger rows that point into an old worktree
follow this same recovery path; Temper never re-reads that old path as merge
evidence.

Use the same private ledger for all scanners and pinned `pr-merge --apply`
commands. They share a per-repository `merge-lock` for the whole pass. A
competing apply refuses rather than waiting on stale state. The lock has a
10-minute lease; an unfinished row whose lease expires is reclaimed atomically
by the next apply, so a crashed scanner cannot wedge later scans. Live leases
and completed claims are never replaced. After a crash, inspect GitHub's merge
and deployment state before relying on later results; per-PR merge receipts and
unverified claims are never automatically removed or reissued. The runner timer
scans every 2 minutes using `pr-merge.json`;
remove the timer or set `allow_merge: false` to stop automatic merges.

#### Unattended condition alerts

`temper vcto alerts` reports unattended VCTO conditions: pull requests blocked
by failing or pending checks, change requests at the current head, held or
expired worker claims, failed workers, failed `main` deployments, and a
scanner that stopped reporting. It runs independently of the workers and the
merge scanner, so a stalled scanner can still be reported.

Preview is read-only: it writes nothing, sends nothing, and needs neither a
token nor the ledger. `--apply` delivers one message per destination and
records the incident state in the shared ledger. Live delivery stays off until
a policy names a destination and the operator supplies credentials.

The watcher writes a heartbeat beside the PR checkpoint after every successful
poll, including quiet polls, so a healthy scanner is distinguishable from a
silent one. The checkpoint itself is never rewritten without a change, which
keeps the dispatch path unit asleep.

```json
{
  "repo": "example/project",
  "blocked_after_seconds": 1800,
  "stuck_after_seconds": 1800,
  "stalled_after_seconds": 600,
  "repeat_after_seconds": 86400,
  "destinations": [
    { "kind": "slack", "target": "C0123456789" },
    { "kind": "telegram", "target": "-1001234567890" }
  ]
}
```

Thresholds are configurable; the defaults are 30 minutes for a blocked pull
request or a stuck claim and 10 minutes for a stalled scanner. An incident
notifies once, stays suppressed for the repeat window, and notifies again only
after a verified recovery and a new occurrence. A failed destination never
re-sends to a destination that already accepted the alert. Alerts carry only
controlled fields — never pull request titles or bodies. Use the same private
ledger as every other VCTO command, and never delete incident rows to force a
re-notification.

Conditions and events are different. A condition persists — a blocked pull
request, a held claim, a stopped scanner — so it notifies once and stays
suppressed until it recovers. An event is a one-shot fact — a worker that
failed, a deployment that broke. An event is reported once, at the moment it
is first observed, and never repeats. Finished claims and old workflow runs
are permanent ledger history, so an event is only news inside the recent
window (default 24 hours). The ledger records the time an outcome was
written; a row with no recorded time is never reported as an event.

The first apply pass is a baseline. It records what is already true and sends
nothing, so enabling alerts never replays yesterday's failures. Later passes
report only what changed.

The example unit files (`deploy/systemd/temper-alerts.service` and
`.timer`) run the check every five minutes. They are not enabled by shipping
this feature; install and enable them deliberately.

#### Trusted fixes for change requests

`temper vcto pr-fix` acts on open PRs whose review decision is changes
requested. It is for authors you trust: the agent runs on the host with a shell
and your user's access. **It is not a sandbox.** The GitHub token is withheld
and Git pushes are redirected to guard against accidents, but that does not
contain a hostile agent or repository.

For each run it gives the listed reviewers' change requests and unresolved
comments to the first agent in the list, in a fresh worktree. The `verify`
script must pass before the change and after it. A passing change is committed
and pushed to the PR branch with a plain push, never to the default, base or a
protected branch. Just before pushing, the PR must still be open with changes
requested. If only the base branch was merged into it meanwhile, the fix is
replayed on the new head and checked again, up to three times; any other new
commit means nothing is pushed. An agent that fails, times out, changes nothing, touches
`.github/` or `.env*`, or breaks `verify` is followed by the next one, so an
agent that is out of credits falls through to another; two agents finding
nothing to change ends the run. List a self-hosted model
last to make it the last resort.

The commit carries a `Temper-Agent-Fix:` trailer, and `pr-merge` will not merge
a PR that has one: **a person merges it**. Other automation that merges PRs is
not bound by this. CI and any preview deploy run on the pushed branch as they
would for any commit.

Define each agent in `temper.yaml` with its own non-interactive flags:

```yaml
agents:
  muse-fix:
    type: exec
    command: muse
    args: [exec, --yolo, "{prompt}"]
  claude-fix:
    type: exec
    command: claude
    args: [-p, --dangerously-skip-permissions, "{prompt}"]
```

Then write an operator-owned policy (mode `0600`, outside the checkout):

```json
{
  "repo": "example/project",
  "authors": ["trusted-login"],
  "reviewers": ["trusted-reviewer"],
  "agents": ["muse-fix", "claude-fix"],
  "verify": "go build ./... && go test ./...",
  "protected_branches": ["main"],
  "max_fixes": 3,
  "agent_timeout": "30m",
  "verify_timeout": "20m",
  "retry_after": "6h",
  "after_push_comment": "",
  "allow_push": true
}
```

Preview lists every change-requested PR and why it is or is not eligible:

```bash
temper vcto pr-fix --checkout ~/project --policy ~/.config/temper/vcto/pr-fix.json
```

`--apply` fixes at most one PR. A head is attempted once; after a failure it is
retried once `retry_after` has passed. After `max_fixes` agent commits the PR is
left for a person. Each agent's output is kept in `.temper/pr-logs/`. The units
`deploy/systemd/temper-pr-fix.{service,timer}` run it every five minutes; edit
their repository and checkout, then enable the timer. Disable the timer to stop.

#### Merge-conflict resolution

For a `conflict` job, the dispatcher launches an independent build-role worker
using the PR author's trusted builder mapping. The route fires only on a
transition into `mergeStateStatus` `DIRTY`, which is a real merge conflict;
`BLOCKED` means review or check requirements are unmet, not a conflict, and
never dispatches this route. Before the worker runs, the dispatcher merges the
PR's base into the isolated worktree so the real conflict is materialized as
conflict markers and an in-progress merge. Without that step the worker inspects
a clean PR-head tree and can wrongly report "no conflicts" for a DIRTY pull
request. The worker is asked to resolve the conflict in the isolated worktree so
the branch merges cleanly onto the base, keeping the intent of both sides, run
focused tests for the touched code, and write `temper-pr-report.md` with the
conflicted files, how each was resolved, test commands/results, risks and any
unresolved ambiguity. Temper snapshots the merge index before the worker starts. Only
worker edits and original conflict paths count toward the 100-file limit, not
cleanly merged base changes. Temper requires an unchanged index, a report and
marker-free regular text files for every original text conflict. Unsupported
conflicts and unresolved markers require input. After verification Temper stages
only those conflict paths and checks for remaining unmerged entries. The job is superseded once the conflict is resolved (mergeability leaves
`DIRTY`) or the head moves. No commit, push, PR comment, review submission,
merge, Linear write or publish handoff is performed; a human or a later
authorized step applies the resolution, and the resulting push is reviewed by
the existing `incremental` route. Worktrees and prompts are not security
sandboxes; only enable this route for trusted PRs and on a restricted runner. On
runner this route remains preview-only until an operator adds `conflict` to the
policy.

#### Bounded concurrent dispatch

`pr-dispatch` applies jobs within explicit limits. `max_concurrent` in the
operator policy bounds repository-wide in-flight launches (default **1**,
maximum 64); each worker's `capacity` bounds its own parallelism; and one
atomic per-PR reservation serializes all conflicting work for the same pull
request, across any number of concurrent schedulers. The reservations run
inside the ledger's immediate transactions on a single connection, so
competing schedulers can never oversubscribe a limit together.

Optionally, `max_concurrent_by_route` layers per-route caps under the global
cap (`{"review": 2, "classify": 1}`): a listed route admits no more than its
cap of concurrent launches per pass (held claims for the pass's jobs count
first), never more than the global pool allows; `0` disables a route's
launches. Unlisted routes are bounded by the global cap alone. The atomic
serial reservation remains the cross-scheduler backstop.

Every dispatch, merge and comment-fix policy load also snapshots the policy
file's exact bytes into the ledger (`policy_versions`, keyed by the sha256 of
the content, first-seen wins). `temper vcto policy list [--file <path>]`
shows recorded versions with first/last-seen times, and
`temper vcto policy rollback <file> <version>` (full hash or unique prefix)
atomically rewrites the file with the stored bytes — restart the service to
apply. Snapshotting is best-effort: a failure warns on stderr and never
blocks a pass.

Within a pass, eligible jobs are admitted oldest-observation-first (fair, so a
quiet PR cannot starve behind a busy one) and independent PR jobs run
concurrently up to the free capacity. Pauses, quotas, inventory freshness,
builder identity and isolation gating all still apply per job. Confirmed
terminal outcomes — completed, failed, cancelled or a refused isolation probe
— release both the dispatch claim and the per-PR slot immediately; uncertain
outcomes retain both until an operator reconciles them, so nothing is
relaunched blindly and held slots keep consuming capacity. Every lease carries
a deadline: on the next apply pass, reservations whose lease has expired are
deleted automatically, so one run that dies without a terminal state cannot
wedge the queue. Expired leases are never released while the deadline is in
the future, so a slow but live run keeps its slot. Replays across a restart
report `already_reserved`; the ledger remains the single state.

Raising `max_concurrent` is a per-repository operator decision with all trust,
quota and pause gates unchanged.

#### Worker performance scoring (advisory)

`temper vcto pr-score --workers WORKERS.json --db VCTO.db [--runs temper.db]
[--window 168h] [--as-of RFC3339]` aggregates each worker's results by task
type from **verified evidence only**: controller-admitted review/recheck
reports (now journaled with findings counts), independently verified
remediation outcomes (journaled at verification), recheck resolution
aggregates (regressions and unresolved findings attribute to the PR's most
recent verified fixer; unverifiable rechecks to the reviewer), dispatch claim
outcomes, run latency from the run store, and **observed** cost from explicit
run cost fields. Missing costs, unknown identities and unclassifiable runs
appear as notes and counts — spend is never inferred from tokens. Verified
successful merges are journaled into the performance ledger and attributed to
the reviewer and fixer at the exact merged head (`merged_prs`), adding merge
success weight to the advisory ranking.

Per task the report shows sample sizes, the observation window, accepted
fixes, regressions, inconclusive runs, median latency (robust to outliers),
observed cost with sample/missing counts, and a confidence label (low under 3
samples, medium from 3, high at 8+ with no missing cost and no inconclusive
runs). Only workers passing the mandatory inventory gates (identity, health,
freshness) receive an advisory rank, each with an explanation; ineligible and
unknown identities are listed with their gate failures. The report is
advisory data only — `pr-score` performs no writes. Runs without
evidence-backed task types are excluded and noted rather than guessed at.

Dispatch may opt in to these rankings with `"prefer_ranked_workers": true`
in the review policy (plus optional `"rank_min_samples"` and
`"rank_window_hours"`, defaults 3 and 168). Preference applies **per task**
(review jobs use review evidence; remediation evidence never steers them),
only among workers that pass every existing eligibility gate (quota, health,
pause, role, repo, model), and only when the worker's entry for that task is
medium/high confidence over the minimum samples. Ordering is deterministic
(rank, quota headroom, worker ID) and the decision checks record why the
ranked worker was preferred. Any ranking-load failure fails open to the
standard gated selection. Rankings are keyed by worker — a worker's bound
model in the policy follows the selection; there is no separate model rank.

`temper vcto sync --operations` also attaches an `automation` snapshot
section (recent journaled verified merges, held claims per worker, active
pauses) that the macOS console renders read-only in its Automation section;
pause/resume stays with the existing control section backed by the same
ledger. Merge blockers and comment-fix results are not journaled yet, so
they are not part of the section.

#### Merged PR reconciliation

For a `reconcile` job, the dispatcher verifies the PR is merged and fetches a bounded read-only evidence summary (`gh pr view`): head SHA, base/head refs, merge commit, mergedBy/at, review decision and check rollup. It resolves an issue only from an unambiguous `VAL-<n>` reference in the branch name; multiple or missing references become explicit blockers. It reads the linked Linear issue with `get_issue` and reports `already_completed`, `canceled_review_required`, `needs_acceptance`, `unknown_workflow_state`, `linear_profile_required` or `no_unique_branch_issue` plus a reason and missing-evidence list. Decisions include the `evidence` object; no Linear mutation is performed, no merged PR is marked Done from a merge alone, and `reconcile` remains read-only and preview-only on runner.

#### Linear handoff and auto-close chain (opt-in, default off)

Three opt-in policy keys link the PR lifecycle to Linear without any Linear
write under the merge lock:

1. **Handoff write (dispatch consumer).** With `"linear_handoff": true` plus
   the `"linear_team"` pin in the review policy (`"linear_owner"` optional —
   when set, the assignee must match). Without a pin, dispatch requires an
   existing assignee UUID and rechecks it before and after the update.
   Team, issue and assignee IDs must be canonical, nonzero UUIDs.
   Dispatch never assigns the issue. Each dispatch
   pass links an open PR from an enrolled, same-repository builder author
   whose branch uniquely names a Linear issue: the
   issue moves to In Review with the PR attached, through the existing
   ledger-claim receipt machinery (preview passes verify read-only; failures
   surface as `handoff_failed` decisions and skip the job).
2. **Gate verification (read-only).** With `"linear_handoff": true` plus
   `"linear_profile"`/`"linear_team"` pins in the merge policy
   (`"linear_owner"` optional, checked only when configured), `pr-merge` requires
   the linked issue to already be In Review with
   this PR attached; otherwise the merge is blocked before any write. The
   gate performs no Linear mutation — a Linear outage fails closed.
3. **Auto-close (reconcile consumer).** With `"linear_auto_close": true` in
   the review policy (which also authorizes the `reconcile` route for apply
   passes), a merged PR with complete evidence — merged, exact head, approved
   review, safe checks — closes its In Review issue through the manual
   closure sequence: ledger claim, evidence comment (merge evidence, not the
   acceptance bundle), revision re-check, Done transition, read-back verify.
   Issues that never handed off stay `needs_acceptance` with no write.

Rollout: enable on one repository, watch dispatch decisions (`handoff`,
`handoff_failed`, `closed`) for several passes, confirm issue assignees match
the owner pin (an owner pin blocks handoffs for issues assigned elsewhere),
then enable the merge-gate key.

The review consumer uses a 45-minute CLI apply timeout and a 50-minute systemd
`TimeoutStartSec` so the CLI has a grace window to finalize a timed-out worker.
When a foreground PR run fails because its context deadline/cancellation expires,
Temper marks the stored run terminal (`failed` or `cancelled`) and releases its
exact dispatch claim automatically. Truly uncertain outcomes still require the
explicit `temper vcto dispatch resolve` recovery path.

Verify with `systemctl --user show temper-pr-review.service -p Result -p ExecMainStatus`
and `journalctl _SYSTEMD_USER_UNIT=temper-pr-review.service -n 20 -o cat`.
Stop the autonomous consumer with
`systemctl --user disable --now temper-pr-review.path`; the watcher and preview
path continue. For an emergency stop, pause the repository or worker in the
dispatch ledger as well. Disable and remove this path unit before reverting to
preview-only operation. Never put the policy file inside a PR checkout.

Stop previews with `systemctl --user disable --now temper-pr-dispatch.path`.
This leaves the watcher and conductor running. Disable any separately configured
apply consumer as well; use the ledger pause controls to stop future launches.

### Worker health refresh (optional)

`temper vcto workers health --once` probes the worker inventory without starting
an agent, sending a prompt, or consuming quota. It checks each worker's CLI
presence and available auth (`codex login status` must be a ChatGPT login;
`claude auth status`, `cursor-agent status`, `omp`, `opencode`, and `muse` are
checked where available). Workers with `provider: spark` also check the configured
Spark `/v1/models` endpoint. No tokens, account IDs, OAuth URLs, or raw probe
output are written to the report or inventory.

It is transaction-safe: every worker must probe as `ready` before the inventory
is atomically replaced with fresh `observed_at` timestamps. The write uses mode
0600; `valid_for_seconds` is set from `--valid-for` (default 30m, capped at 24h).
If any probe fails, the previous inventory stays untouched and the command exits
nonzero; `--dry-run` prints the same report without writing or failing the exit
status. Inspect the report before relying on a refresh.

```bash
temper vcto workers health --once --dry-run
temper vcto workers health --once --valid-for 30m
```

The optional Spark endpoint comes from `--spark-url` or `TEMPER_SPARK_URL`
(the systemd template sets the runner endpoint). A binary-only harness such as
`omp` or `opencode` is ready when its CLI is present; their provider quota is
still evaluated separately by `pr-dispatch`.

On a systemd user host, install the timer and service:

```bash
install -Dm644 deploy/systemd/temper-worker-health.{service,timer} -t ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now temper-worker-health.timer
systemctl --user start temper-worker-health.service
journalctl _SYSTEMD_USER_UNIT=temper-worker-health.service -n 20 --no-pager
```

Verify `systemctl --user show temper-worker-health.service -p Result -p ExecMainStatus`
and inspect a report; successful workers have newer `observed_at` timestamps.
If a probe fails, fix the reported worker/auth (or correct its inventory entry),
then rerun the service. Disable the timer with
`systemctl --user disable --now temper-worker-health.timer`; the existing
inventory and all other Temper services remain available.

### Headless quota refresh (optional)

`--profile` selects Linear only. By default the conductor reads the active Hermes
profile with `hermes quota status --cached --json`. Use `--quota-profile NAME`
only for a separate Hermes account. A cache 15 minutes old is already stale,
so a 30-minute timer cannot rely on a one-time refresh.

On a headless host with Hermes in `~/.local/bin`, install the `quota` plugin.
The PR dispatch service already carries `--refresh-quota` for its own bounded
preflight; the conductor uses this optional systemd drop-in:

```bash
hermes plugins install quota --enable
install -Dm644 deploy/systemd/temper-conductor.service.d/quota.conf \
  "$HOME/.config/systemd/user/temper-conductor.service.d/quota.conf"
systemctl --user daemon-reload
systemctl --user start temper-conductor.service
journalctl _SYSTEMD_USER_UNIT=temper-conductor.service -n 10 --no-pager
```

The drop-in refreshes the active profile only when the cache is older than
10 minutes. For a named quota profile, pass `--profile NAME` before `quota` in
the drop-in as well. A failed refresh does not stop the pass: the conductor
still checks freshness and uses Spark if there is no eligible quota window.

### Legacy: hourly triage only

Use this timer **instead of** a conductor sweep for the same teams. It starts in preview mode. The journal can contain issue titles and generated criteria; treat it as private.

`~/.config/systemd/user/temper-triage.service`:

```ini
[Unit]
Description=Preview Linear triage with Temper

[Service]
Type=oneshot
UMask=0077
TimeoutStartSec=12min
ExecStart=%h/.local/bin/temper vcto triage sweep --profile work --config %h/.config/temper/temper.yaml --db %h/.config/temper/vcto/vcto.db
```

`~/.config/systemd/user/temper-triage.timer`:

```ini
[Unit]
Description=Run Temper triage hourly

[Timer]
OnCalendar=hourly
Persistent=true

[Install]
WantedBy=timers.target
```

```bash
systemctl --user daemon-reload
systemctl --user start temper-triage.service
journalctl --user -u temper-triage.service -n 100 --no-pager
systemctl --user enable --now temper-triage.timer
systemctl --user list-timers temper-triage.timer
```

For unattended operation after logout, check `loginctl show-user "$USER" -p Linger` and arrange lingering with the host administrator if needed. `Persistent=true` can trigger a missed run on startup.

Check the preview for per-issue blockers. Only after approving the route, estimate and enrichment policy, append `--apply` to `ExecStart`, change the service description, and run `systemctl --user daemon-reload`. Check the next pass in Linear. To stop future runs, use `systemctl --user disable --now temper-triage.timer`; this does not undo changes or cancel an already running service.