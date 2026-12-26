# v0.9 plan: additional work sources and automation breadth (VAL-5089)

Scoped plan against the current code. Roadmap status lives in
[ROADMAP.md](ROADMAP.md#v09--automations-and-external-work-sources-partial);
this doc defines adapter requirements, priorities, and slice exit criteria.

## Current state

- One read path is generic: `vcto.PRSource`
  (`ReadPRs(ctx, repo) []ObservedPR`) and `vcto.IssueSource`
  (`ListIssues(ctx, team) []ObservedIssue`) in `internal/vcto/worksource.go`,
  implemented by `GitHubPR` (via `gh`) and `LinearIssues` (via the Linear
  MCP session). Observation types (`ObservedPR`, `ObservedIssue`) already
  carry the fields reconciliation and triage need.
- The guarded write chain is Linear-specific beyond that seam: triage,
  handoff (`internal/vcto/handoff.go`), and closure
  (`internal/vcto/closure.go`) speak Linear tool names and pins (team UUID,
  assignee UUID, profile). PR-side automation (review dispatch, merge gate,
  comment-fix) is GitHub-specific via `gh`.
- Scheduling exists (`conductor --interval`, systemd timers); per-automation
  budgets, templates, and run notifications do not.

## Adapter contract (requirements for any new source)

A source counts as done when it satisfies all of these:

1. **Read parity:** implements `PRSource` and/or `IssueSource`, mapping to
   the existing observation types with stable identity (source-native ID +
   human identifier) and `UpdatedAt` on every row — reconciliation rejects
   rows missing either.
2. **Enrollment scoping:** reads are bounded to enrolled repos/teams via
   `Enroll(...)`; a source must never widen scope on its own (no implicit
   "all projects" queries).
3. **Dedupe key:** every externally visible write carries a deterministic
   idempotency key in the ledger (the `ClaimAction` pattern: one claim per
   issue+action, retained on uncertain outcomes). Sources must expose this
   so retries cannot double-post.
4. **Untrusted content:** issue/PR text, titles, and attachments are data,
   never instructions. Prompts must keep framing external content as
   untrusted (as dispatch prompts already do), and fetched attachments are
   bounded (size cap, text-safe MIME types only, no execution).
5. **Auth:** credentials come from the environment/profile machinery used
   today (gh token, MCP OAuth profile, or a named API-token env var) —
   never hardcoded, never committed. `doctor` must report missing auth with
   a `fixes` entry.
6. **Write gating:** state transitions reuse the existing guarded sequences
   where semantics match (preview → claim → write → read-back verify →
   finish). A source whose API cannot read back its own writes may only
   claim, write, and report `unverified` — never silently assume success.

## Priority order

1. **GitHub Issues** (first). Same `gh` auth and enrollment as the PR
   source; zero new credentials. Closes the loop for repos whose backlog
   lives in issues rather than a tracker. Exit: issues appear in
   reconciliation/triage reads for enrolled repos; triage can propose, and
   guarded writes stay operator-confirmed.
2. **Generic webhook ingestion** (second). One authenticated inbound path
   (shared secret, size-limited JSON) that normalizes events into the
   observation model, serving every other source's notifications without
   per-vendor polling or SDKs. Exit: a webhook POST creates a deduped,
   enrolled job visible in dispatch preview; unsigned/oversized payloads
   are rejected before any ledger write.
3. **GitLab issues/MRs** (third). Only when a real user needs it: adds a
   second forge's auth (PAT via env) and MR-shaped PR observations.
4. **Jira** (last). Highest credential/API-churn cost (Cloud REST +
   Atlassian tokens, project/permission model differs from team scoping).
   Revisit only with a named user; the webhook path (item 2) covers most
   Jira notification needs without a native adapter.

Explicitly not prioritized: two-way sync/mirroring between trackers
(Temper reads sources, writes outcomes — it is not a sync engine).

## Attachment and remote-document context

- Fetch lazily at task-build time, bounded (e.g. 256 KiB text per
  attachment), MIME-allowlisted to text formats, rendered into the task
  prompt inside the existing untrusted-content framing.
- Never execute or shell out to fetched content; links stay links.
- Cache by source ID + updated-at in the worktree `.temper/` area only.

## Automation breadth (same epic, after sources)

- **Templates:** named parameter sets for recurring conductor/dispatch runs
  stored with policy; a template launch is still a normal guarded run.
- **Budgets per automation:** extend the existing per-task cost cap with a
  per-automation envelope (runs/day + cost/day) enforced at pool-load time,
  fail-closed for that automation only.
- **Notifications:** run-finished events to the existing Slack connector
  path (success/failure/intervention), reusing alert dedupe in the ledger
  (`alert_state`) so storms cannot spam.
- **Auto-approval:** stays off by default. The only sanctioned form is the
  ledger-gated chains already shipped (dispatch apply with claims, merge
  gate, comment-fix), each with receipts and opt-in policy keys.

## Non-goals

- No general-purpose sync engine between trackers.
- No source-specific prompt dialects; context templates parameterize data,
  not instructions.
- No new daemon: sources ride the existing conductor/dispatch timers.
