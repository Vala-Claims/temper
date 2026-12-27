# Using Temper

To supervise a coding agent in a checkout, use `temper run`. To see GitHub PRs alongside Linear tickets, use `temper vcto sync` or the Mac dashboard. For hourly Linear routing, run `temper vcto triage sweep` on the host that owns the schedule. It does not need the Mac app.

## Try the dashboard without connecting accounts

On macOS 15 or later, [install the dashboard](../README.md#native-macos-dashboard) and choose **Load Sample**. To see exactly what the CLI supplies, run this from a Temper checkout with Go 1.27.5 or newer:

```bash
demo=$(mktemp -d)
go build -o "$demo/temper" ./cmd/temper
"$demo/temper" vcto snapshot --fixture internal/vcto/testdata/factory.json \
  --as-of 2026-11-18T02:00:00Z > "$demo/sample.json"
printf '%s\n' "$demo/sample.json"
```

Open the printed path with **Open Snapshot…** (⌘O). Expect two open PRs, one ticket in review, one in progress and one completed in the sample's last 24 hours. The fixed observation times can trigger a stale warning. No Linear, GitHub or model credentials are needed. Opening a file is for viewing; it does not switch accounts or redirect live actions to sample data.

## Supervise a coding run

[Install the CLI](../README.md#install), configure a provider using [the example config](../examples/temper.yaml), then enter the checkout you want the agent to work in.

```bash
temper run --plain "Run the existing tests and explain any failures without editing files"
```

`--plain` changes output, **not permissions**. An agent can run commands and change files. Use a disposable checkout for experiments. With the run ID from the session, use `temper inspect <run-id>` to review the record or `temper continue <run-id>` to resume it. Run `temper` without arguments for the interactive terminal UI.

In the terminal UI, `tab` cycles panes (log, model I/O, sessions, VCTO). The log pane is searchable: press `/`, type to filter events live (the footer shows the match count), `enter`/`esc` to stop typing while keeping the filter, and `esc` again to clear it. Search runs over already-loaded events — no extra I/O — so the terminal stays responsive on long runs. Press `d` for the diff viewer: it opens the latest patch (or `git diff` output) in the run with `+`/`-` lines colored, `↑`/`↓` cycle earlier diffs, and `esc` closes. The VCTO pane also lists the five most recent verified merges from the ledger. The footer shows the workspace git branch and dirty count (refreshed every few seconds), `a` toggles reflex human/auto, and the terminal bells when a run finishes or recovery needs approval.

## Connect a workspace and refresh the dashboard

Use an authenticated GitHub CLI (`gh`), Node.js and `npx`. Run the following as the account that will run Temper. Pick a separate profile name per Linear workspace and use it consistently on this machine.

```bash
gh auth status
temper vcto linear connect --profile work
temper vcto linear directory --profile work
```

Complete OAuth and confirm the directory lists the expected team and members. Replace the two example values below with a GitHub repository and the **team UUID** from the directory, not the ticket prefix.

```bash
REPO='OWNER/REPO'
TEAM='TEAM_UUID'
store="${XDG_CONFIG_HOME:-$HOME/.config}/temper/vcto"
mkdir -p "$store"
temper vcto sync --profile work --repo "$REPO" --linear-team "$TEAM" \
  --db "$store/vcto.db" --output "$store/dashboard-snapshot.json"
```

Sync reads the services and writes local history and a snapshot. It does not edit tickets or PRs. Add `--operations` (and optionally `--watch-state` / `--runs-db`) to include the read-only operations rollup — queue depth/age, active claims, distinct PRs, run outcomes, report availability, latency, worker utilization and explicitly observed/unknown costs. Open that JSON in the dashboard. For subsequent **Sync now** runs, set the repository, checkout, team and matching Linear profile in Settings.

| Dashboard area | What to use it for |
| --- | --- |
| Overview | Fleet counts, worker health and the time-windowed operations rollup with source timestamps and stale/unknown markers. |
| Work | Compare tickets and PRs. Check the repository and source timestamps first. |
| Evidence | Inspect the evidence behind the current work state. |
| Triage | Preview one explicitly routed ticket. This is not a batch sweep. |
| Assign | Launch coding work on a worker. This is different from setting a Linear assignee. |
| Control | Run a conductor pass. This does not install an hourly timer or enable the sweep. |

**Using a non-default profile?** The dashboard uses the Linear profile from Settings for sync, directory lookup, triage, assignment, handoff, conductor passes and closure. Pass the same `--profile` when running these commands in a terminal.

**Control** requires a CLI that supports `temper vcto conductor --once --json`. If the report is incompatible, update the CLI. If you requested an apply, check the affected tickets and PRs before trying again: a missing report does not mean the writes failed.

## Watch PR changes without running Linear triage

Sign in to `gh` on the watcher host. From the target checkout, run:

```bash
temper vcto watch-prs --repo OWNER/REPO --interval 2m
```

The first JSON line has `baseline: true` and an empty `changes` array. Later lines
report changes to PR heads, drafts, discussions, reviews, checks and statuses.
Stop with Ctrl-C; restarting with the same checkpoint does not replay the baseline.
Use `--once --state PATH` to test with a separate checkpoint. Polling can miss
short-lived changes between reads.

For an always-on host, install the [watch service](TRIAGE_SWEEP.md#fast-github-pr-watch-optional)
and optionally [preview jobs when the checkpoint changes](TRIAGE_SWEEP.md#pr-event-dispatch-optional-preview-first).
A selected worker is a proposal, not a running agent. Neither service requires the desktop app.

## Get alerted when the automation stalls

Preview the unattended conditions — blocked pull requests, stuck workers, failed
deployments and a stopped scanner — without sending anything:

```bash
temper vcto alerts --repo OWNER/REPO --state ~/.config/temper/vcto/pr-watch.json \
  --db ~/.config/temper/vcto/vcto.db --policy ~/.config/temper/vcto/alert-policy.json
```

Preview writes nothing and sends nothing. Adding `--apply` delivers one Slack or
Telegram message per condition and records the incident in the shared ledger, so
a repeated scan stays quiet. Copy `deploy/alert-policy.example.json`, name a
destination, and see [the alert runbook](TRIAGE_SWEEP.md#unattended-condition-alerts).

## Preview hourly triage on Linux

1. On the Linux host, check `temper vcto triage sweep --help`. If the command is missing, install a build that includes it. Connect Linear on that host under the service account; a Mac login is not shared.
2. Configure [routes, owner UUIDs, estimates and enrichment](TRIAGE_SWEEP.md#configuration). A project or label selects the first matching route. Estimates are configured values (1, 2, 3 or 5), not a model's assessment of complexity. When neither a route nor a default supplies points, the sweep omits the estimate.
3. Set `TEAM` and `store` on that host as above. Preview one team:

```bash
temper vcto triage sweep --profile work --linear-team "$TEAM" --db "$store/vcto.db"
```

Compare the proposed owner, points, cycle, acceptance criteria and blockers with the tickets in Linear. **Preview can send ticket titles and descriptions to the configured model** even though it does not edit Linear. A pass considers at most 25 candidates across teams, including blocked tickets.

**Before enabling writes:** `--apply` moves every eligible candidate in that pass to Todo and leaves its Linear priority unchanged. Story points do not affect priority. The separate single-ticket command `temper vcto triage ISSUE` still proposes Urgent. The command makes a fresh plan; it does not apply a saved preview. If verification fails, inspect the ticket before retrying.

For triage alone, schedule the [standalone hourly timer](TRIAGE_SWEEP.md#legacy-hourly-triage-only) on one host. Alternatively, `temper vcto setup --install-systemd` installs a [30-minute conductor timer](TRIAGE_SWEEP.md#conductor-timer) that previews triage and selects a review provider. Do not run independent writers on the same team: separate hosts do not share claims.

## When the view looks wrong

- **Stale snapshot:** observations older than 15 minutes are marked stale. Run live sync. `--cached` reads the last complete observation and does not refresh its source timestamps.
- **Empty history or missing actions:** compare `--db` paths. Without an override, the CLI uses `.temper/vcto.db` relative to its working directory. The dashboard uses the user-level store shown above.
- **Wrong workspace:** check `linear directory` with the exact profile and service account. Changing the snapshot file does not change the profile.
- **No routing:** check matching projects or labels, assignees, blocking dependencies, the team's Todo state and active cycle, and missing criteria. Inspect the per-ticket blockers, not just the process exit code.

See [architecture and data locations](ARCHITECTURE.md#high-level-system) and [VCTO rollout](VCTO_ROLLOUT.md) for more detail.