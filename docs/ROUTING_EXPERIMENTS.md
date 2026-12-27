# v0.11–v0.12 plan: adaptive routing experiments and policy learning (VAL-5088)

Scoped plan against the current code. Roadmap status lives in
[ROADMAP.md](ROADMAP.md#v011--evaluation-parallelism-and-tournaments-later)
and [ROADMAP.md](ROADMAP.md#v012--learn-later); this doc defines the safe
experiment/rollback boundaries before any implementation.

## Current state (the foundation experiments build on)

- **Evidence:** `temper vcto pr-score` builds merge-weighted per-worker,
  per-task rankings from verified outcomes (admitted reviews, verified
  remediation, journaled merges) with confidence labels derived from sample
  counts (`internal/vcto/pr_performance.go`).
- **First consumer (shipped):** opt-in `prefer_ranked_workers` in dispatch
  (VAL-5081) reorders only already-eligible workers, per task, and fails
  open to the standard gated selection.
- **Gates that experiments must never bypass:** worker eligibility
  (quota/health/pause/role/repo/model), ledger claims (`ClaimAction`
  receipts), the merge gate, and per-pass `max_concurrent` reservations.
- **Concurrency today:** one global `max_concurrent` per dispatch policy
  (raised to 4 on the runner), with optional per-route caps layered under it
  (slice 1, shipped). Policy files are version-snapshotted into the ledger
  on load with `policy list`/`rollback` (slice 1, shipped).

## Safety boundaries (apply to every experiment)

1. **Opt-in only.** Every behavior change ships behind a policy key,
   default off, and fails open to today's behavior when its evidence is
   missing. The kill switch is always "turn the key off".
2. **Gates are not experiment surface.** Experiments may reorder or select
   among eligible candidates; they may never resurrect an ineligible
   worker, skip a claim, or weaken merge/review verification.
3. **Journaled decisions.** Every experiment-influenced selection records
   policy version + reason in the decision checks (as ranked preference
   does today), so outcomes attribute cleanly in `pr-score`.
4. **Budget caps.** Exploration is spend: each experiment carries a hard
   cap (extra runs/day and cost/day) enforced at pool-load time, like the
   per-automation budget in the v0.9 plan (`docs/WORK_SOURCES.md`).
5. **No automatic promotion.** Offline analysis may propose a policy
   change; a human applies it. Promotion requires held-out evidence, not
   the data the change was tuned on.

## Slices, in order

### 1. Per-route concurrency + policy versioning (prerequisite) — shipped

- `max_concurrent_by_route` in the dispatch policy: per-route caps layered
  under the global cap (a route may use less than the global pool, never
  more). Enforced in the same reservation path that enforces the global
  cap today. This closes the VAL-5083 residual.
- Policy versions: snapshot each policy file's content hash into the
  ledger on load (first-seen wins), exposing `temper vcto policy list`
  (version, hash, first/last seen) and `temper vcto policy rollback
  <file> <version>` (writes the stored bytes back, then the operator
  restarts the service). Rollback is a file restore + restart — no live
  mutation of a running pass.

Exit: two routes with different caps enforced concurrently in a test;
rollback restores byte-identical policy and `doctor` reports it valid.

### 2. Tournaments (v0.11): parallel candidates, verified winner

- For an eligible job, run up to N candidate attempts in parallel
  worktrees (existing `workspace.Manager`; stale pruning already bounds
  leaks), each with its own claim receipt.
- Winner selection reuses existing verification unchanged: first candidate
  whose checks pass review/verification wins; losers' worktrees are
  released, outcomes journaled per candidate (worker, model, cost,
  latency) so `pr-score` learns from tournaments too.
- Hard caps: max candidates per job, per-tournament cost envelope, and a
  global tournament concurrency share so tournaments cannot starve normal
  dispatch.

Exit: a tournament on a fixture PR picks the verifying candidate, journals
all attempts, and leaves no worktree behind; with the flag off, dispatch
is byte-identical to today.

### 3. Historical replay (v0.11/v0.12): selection replay before execution replay

- Phase A (selection replay): re-run *selection* (eligibility + ranking)
  over journaled historical job contexts and compare picks against what
  shipped. Pure, dry-runnable, no worker spend. This validates ranking and
  threshold changes before any live change.
- Phase B (execution replay): only for benchmark-pack tasks in fixtures,
  never for arbitrary historical PRs (heads moved; replays would be
  fiction).

Exit: replay report over the runner's ledger quantifies pick agreement
and estimated quota/cost deltas for a candidate policy.

### 4. Threshold and recovery-order learning (v0.12)

- Reflex thresholds and recovery ordering become sweepable offline over
  recorded runs (the run store already persists outcomes; `RunTelemetry`
  collection is the remaining gap named in the roadmap).
- Optimize on a training window, validate on a held-out window, report
  effect size with sample counts. Promotion is a human-applied policy
  version (slice 1), never an automatic write.
- Contextual-bandit exploration stays out until per-task sample counts in
  `pr-score` regularly reach the high-confidence band; fixed
  epsilon-style exploration under the budget caps above is the ceiling
  until then.

Exit: a threshold proposal with held-out improvement and confidence
intervals, applied (or rejected) as a versioned policy change.

### 5. Canary rollout for policy changes

- Any new opt-in behavior rolls out by deterministic bucket (hash of
  repo+PR number) at operator-set percentages (0/10/25/50/100), per route.
- The bucket key is in the decision journal, so canary vs control outcomes
  compare directly in `pr-score` without new telemetry.
- Rollback = percentage to 0, or policy rollback (slice 1). Both are
  operator actions on purpose.

Exit: a canary at 25% shows both arms in decisions and `pr-score` splits
them by policy version.

## Non-goals

- No self-modifying thresholds in the running process.
- No tournament over merge authority: candidates produce evidence; the
  existing merge gate still decides.
- No cross-repository learning transfer without an explicit opt-in key
  (priors stay per-repo until slice 3 proves transfer safe).
