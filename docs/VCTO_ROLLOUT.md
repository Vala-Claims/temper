# VCTO rollout

## Observe one repository first

`temper vcto target` shows the effective repository without contacting GitHub or Linear. `temper vcto sync` uses it when no `--repo` is supplied. To persist an override, add this to your Temper YAML configuration:

```yaml
vcto:
  default_repo: example-org/example-repo
```

The repository precedence, applied in order, is:

1. `--repo` flag
2. `vcto.default_repo` in Temper YAML config
3. `origin` remote of the current Git checkout (when it is a GitHub URL)
4. shipped default (`Vala-Claims/temper`)

`temper vcto target` reports which source won in its `source` field (`flag`, `config`, `git`, or `default`), and `temper vcto sync` copies that label to `active_source` in its snapshot, which the native dashboard renders under "Active repository".

An invalid or inaccessible selection at step 1 or 2 is **rejected with an error**; it never silently falls through to a lower-priority source. A per-run `--repo` overrides config; repeat it for explicit multi-repo enrollment. The first flag is the active target displayed in the JSON and dashboard. Selecting a target does not grant write access, and a failed read does not fall back to the default. Use an explicit Linear team UUID and the authorized OAuth profile. Keep auth and private exports out of source control.

Run `temper vcto sync --profile PROFILE --linear-team TEAM_UUID` for a live, read-only observation. Compare the snapshot against the existing GitHub and Linear workflow: enrolled repositories, open PRs, current-head review status, candidate issue links, and counts. Investigate mismatches before expanding the scope. `--cached` returns the last complete observation for that scope; do not treat it as evidence of live readiness. Pass `--workers INVENTORY.json` to include worker and quota health in the snapshot.

### Live worker occupancy (IDE and ad-hoc agents)

Pass **`--workers`** together with **`--checkout`** (local Git root for the enrolled repository) on sync to probe live Cursor, Hermes, OpenCode, Muse, Goose, Claude Code, and Codex sessions before summarizing worker capacity. Scoped sessions — workspace path under the checkout — raise the worker `active` count used for display and for dispatch preview when you pass the same `--checkout`. Sessions with no workspace path appear in `external_sessions` but do **not** consume capacity (Hermes often has no path).

Dispatch launch and assign apply probe the checkout automatically before reserving a worker, so factory launch will not step on a scoped IDE session on that tree. Inspect occupancy between syncs with:

```bash
temper vcto workers probe --checkout /path/to/clone --workers INVENTORY.json
```

Dispatch preview accepts `--checkout` for the same merge. Temper-supervised runs in `.temper/temper.db` remain separate from `external_sessions`; they are not ingested as fake run rows.

## Shadow comparison against existing automation

While the existing automation (current bots, reviewer pool, acceptance runner) remains the sole writer, run `temper vcto sync` alongside it on the same repositories and teams. Over several cycles, record where Temper's view diverges from what the current automation reports:

- PR inventory and current-head review status
- Candidate issue links and In Review / In Progress counts
- Worker availability and quota readings

A divergence is a signal to investigate, not to work around. Do not start write paths until the read path agrees with the upstream systems.

## Assign ownership before enabling writes

| Action | Owner during observation | Enablement requirement |
| --- | --- | --- |
| Linear triage and agent dispatch | Existing operators and automation | Explicit issue routing, accountable owner, and a verified launch path |
| Slack review requests | Existing review automation | One sender per repository and a shared deduplication ledger |
| GitHub merge | Existing authorized operators | Independent current-head approval, successful required checks, and normal GitHub protections |
| Production acceptance and Linear closure | Existing acceptance operators | Trusted deployment evidence, successful functional checks, and no outstanding manual work |

Record who owns each action, the scope, the cutover time, and the decision evidence in the pilot ticket. Stop invoking write commands to roll back to observe-only. Preserve the SQLite ledger and existing receipts; verify uncertain actions in the upstream systems before retrying or handing back ownership. Do not run the old and new write paths in parallel for the same scope.

## Auditable pause and rollback

Every write path Temper performs is guarded:

- Linear writes (`triage apply`, `handoff apply`, `acceptance close`) require an `--expected-updated-at` revision captured from a preview, journal a claim in the shared SQLite ledger, re-read to confirm nothing changed, and verify by read-back. An uncertain write leaves the claim in the ledger for operator inspection — it is never replayed blindly.
- Dispatch launches reserve capacity in the ledger keyed by a stable job ID, so a duplicate launch cannot double-spend a worker.
- Review reminders dedupe per PR head in the ledger.
- Protected merges send the expected head SHA to GitHub and report a merge only after GitHub confirms it; they never use an admin override.

To pause: stop invoking the write commands. The ledger and receipts are preserved, so in-flight work remains auditable and can be resumed or handed back without losing state. To roll back to observe-only: simply stop running `--apply`; every preview command remains safe to run.

## Full-cycle chain order

A full cycle from triage to Linear closure runs the write commands in this order:

1. `triage apply`
2. `assign`
3. `dispatch launch`
4. `publish`
5. `handoff apply` — **the PR must still be open at this point**
6. `review schedule` (or `review merge`)
7. merge
8. `acceptance observe` / `acceptance assemble`
9. `acceptance close`

**Handoff before merge is a hard constraint, not just a preferred order.** `handoff apply` requires an existing **open**, non-draft PR at the expected head; a PR that GitHub already reports as merged can never be handed off, because there is no longer an open PR to link. If `publish` is followed directly by a merge, the handoff step is permanently skipped for that issue — it cannot be run retroactively afterward.

`acceptance close` requires the issue to already be **In Review**, which is the status `handoff apply` sets. Running close while the issue is still in Todo (because handoff never ran) is rejected: close cannot be reached straight from Todo.

For a single merged PR, preview the stricter reconciliation path explicitly:

```sh
temper vcto acceptance close "$ISSUE" --repo "$REPO" --linear-team "$TEAM_UUID" --owner "$OWNER_UUID" --bundle acceptance.json --merged-pr "$PR" --merge-sha "$MERGE_SHA"
```

Check `state: preview`, the issue UUID, `from_state`, `done_state` (the team's unique Done ID), and `deployments`. Repeat the same command with `--apply --authorize-merged-close --expected-updated-at "$EXPECTED_UPDATED_AT"` using the preview revision. This is separate from PR merge authorization. No sweep closes issues on merge.

The branch must uniquely identify the issue, GitHub must confirm the full lowercase merge SHA, approval and successful checks, and every bundle change must match that repository/PR/SHA. Use a trusted acceptance bundle with post-merge runs for all required targets. Both invocations read each target via `vcto.acceptance.observers`; even a reachable ancestor is insufficient if the live tip differs. A blocker prevents comments and state writes. An already completed issue is a no-op. After an uncertain write inspect Linear and the shared ledger rather than retrying with a different revision.

This ordering was violated during a full-cycle pilot: `publish` was followed directly by merge, so `handoff apply` had no open PR left to link, and `acceptance close` was blocked because the issue was still Todo instead of In Review. Run `handoff apply` immediately after `publish`, before any merge, on every full-cycle pass.

## Incremental rollout

Expand one action at a time — Linear triage first, then dispatch, then Slack review requests, then protected merge, then acceptance closure — with operator sign-off at each step. At each stage verify the read path still agrees with upstream before enabling the next write.

Before expanding, record one controlled test from triage through closure. Verify that stale review or check state blocks merge, and that a wrong deployed revision or missing evidence blocks closure. This runbook does not establish that the pilot has passed: live rollout, automated dispatch, and production evidence-backed closure require the corresponding integration work and verification.

## Before enabling live actions

Confirm private team/cycle and repo/service mappings, approved providers per repo, trusted review identities and rulesets, production synthetic accounts and artifact retention, and the always-on host. Default merge ownership: authorized human/merge queue in the pilot, with policy-controlled merge opt-in per repository only after validation. No live Slack, Linear, Vala repos or GCP changes are needed for the offline slice.

## Conductor loop and the hydrogen review trigger

`temper vcto conductor` is the headless factory loop for an always-on host. It drives the same read model as `sync` and, with `--apply`, the guarded write chain. Observe-only is the default so a cold start matches the read-parity stage above.

```bash
temper vcto conductor --repo example-org/example-repo --linear-team TEAM_UUID --once
temper vcto conductor --repo example-org/example-repo --linear-team TEAM_UUID --interval 60s --apply --channel CHANNEL_ID --reviewer REVIEWER_ID
```

Each pass reconciles into the shared ledger, probes occupancy when configured, and runs the review scheduler only with `--apply`. Protected merges also require `--merge-authorized`. Optional `--triage` and `--review` stages follow. `--review` selects a provider; it does not launch a worker. Use `--interval` for a foreground loop or `--once` when a timer owns the schedule.

### Roll out PR event routing separately

1. Start the [GitHub-only watcher](TRIAGE_SWEEP.md#fast-github-pr-watch-optional) with a private checkpoint. Compare the baseline and subsequent changes against GitHub.
2. Enable the [dispatch preview](TRIAGE_SWEEP.md#pr-event-dispatch-optional-preview-first). Check the proposed worker, pause reasons, inventory freshness and quota. Validate the actual builder mappings with `--policy` before enabling any route.
3. For an approved pilot, restrict the policy to one route and use `--job` to select a single job. Inspect the run and ledger before expanding access. PR dispatch does not authorize publishing, merging or closing Linear tickets.

The **hydrogen** review path is the GitHub-authoritative gate already used by `review schedule` and `review merge`: a PR is merge-ready only when its current head carries an independent approval and all required checks pass. The `request-review` trigger is that same gate — it reads the current-head review state and check rollup from GitHub and reports `ready` / `needs_review` / `blocked`, with no separate approver process. Because the gate is the single source of truth, the hydrogen flow needs no additional in-repo protocol: `review schedule --apply` posts the Slack reminder for `needs_review` PRs and `review merge` performs the protected merge for `ready` ones, both deduplicated per head in the ledger.

## Deferred items: dispositions

The three v0.6 deferrals carry an explicit decision here, not only in close comments.

1. **Cycle-scoped burndown — shipped.** History fact rows (`SnapshotFact` in `internal/vcto/history.go`) now carry `Cycle` (`json:"cycle,omitempty"`): the modal non-empty cycle among the projected issues, ties broken on the name, so one row names one cycle with no second read path. `AppendSnapshotFact` round-trips it through its read-back verification, `temper vcto sync --history` replays it, and the desktop Timeline gained a cycle picker beside the 24h/48h/7d window picker that filters the drawn series; the existing window numbers are unchanged.
2. **Decider live calibration — kept, operator-run.** The Strands Decider bands (≥0.9 act / 0.5–0.9 confirm / <0.5 human) were fitted on public short-classification traffic and are **uncalibrated** for VAL tickets until measured. The serve process lives on the operator's Apple-silicon Mac; Temper only speaks HTTP to it and owns no server lifecycle:

   ```
   pip install "strands-decider[mlx]"
   strands-decider serve --device mlx
   ```

   Then point `vcto.decider` at it (`kind: strands-http`, `url: http://127.0.0.1:<port>`, `checkpoint: <served checkpoint>`), confirm the row in `temper vcto connectors list`, and record per band the share of `triage` / `assign` / `dispatch` previews whose advisory matched the operator's own mapping. Measure against your closed pilot triage tickets plus the fixtures in `internal/vcto/testdata/`. Until that run is recorded, cite the bands as uncalibrated, not verified.
3. **Assign-preview harness suggestion — dropped.** The `assign` preview defers its harness suggestion on purpose: that preview reads only the workers fixture, so a second fixture read would change a display-only JSON shape for no operator gain. The same suggestion comes from `temper vcto dispatch` on the same fixture.

## Triage sweep

`temper vcto conductor --triage` adds the Linear triage sweep stage to each pass: it discovers every active Triage-status issue, routes it to a repository/owner/estimate from `vcto.triage` config, appends enricher-drafted acceptance criteria (only under `--apply`), and moves the issue to Todo through the same guarded write chain the per-issue `triage` command uses. Observe-only is the default; `temper vcto triage sweep` previews a pass on demand. See `docs/TRIAGE_SWEEP.md` for configuration and the always-on-host (runner) deployment runbook.