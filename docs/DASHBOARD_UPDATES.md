# Dashboard updates evaluation (Sparkle / App Store)

Evaluation for VAL-5090. **Implemented for VAL-5425** — see the Sparkle
section of [DASHBOARD_RELEASE.md](DASHBOARD_RELEASE.md) for key custody,
feed URL, and rollback procedure. This file remains the decision record.

## Current state

The dashboard ships as a Developer ID–signed, notarized DMG attached to a
GitHub release, cut by tagging `dashboard-v*` (see
[DASHBOARD_RELEASE.md](DASHBOARD_RELEASE.md)). Users download updates
manually. `MARKETING_VERSION` is `0.4.0` with a static
`CURRENT_PROJECT_VERSION` of `1` in `desktop/project.yml`; neither is wired
to the release tag today.

Two facts about the app shape every option below:

- The console is a **driver for the local `temper` CLI** (pause, dispatch,
  assign, health panels launch `TemperCLI` subprocesses such as
  `temper vcto ...`, and indirectly `gh`/`npx`).
- It reads/writes runner-local state (ledger at
  `~/.config/temper/vcto/vcto.db`, snapshot files) and opens user-chosen
  paths.

## Sparkle auto-update

Sparkle 2 is the standard fit for a Developer ID app distributed outside
the App Store. The existing pipeline already produces everything Sparkle
needs except the feed and the update signature:

- **Feed:** an `appcast.xml` listing enclosure URLs, versions, and
  signatures. Hosting options that fit current infra: a GitHub release
  asset on a rolling `releases` tag, or the project site. The feed URL is
  pinned in `Info.plist` (`SUFeedURL`, HTTPS only).
- **Signing:** EdDSA (Ed25519), generated once with Sparkle's
  `generate_keys` tool. The public key goes in `Info.plist`
  (`SUPublicEDKey`); the private key signs each release archive
  (`sign_update` / `generate_appcast`). Per Sparkle docs, run
  `./bin/generate_keys` once; the private key never ships in the app.
- **Deltas:** `generate_appcast` can emit binary delta updates between
  versions, shrinking download size. Optional for a ~35 MB-class app;
  revisit when DMG size grows.
- **Versioning prerequisite:** Sparkle compares `CFBundleVersion`. The
  static build `1` must become monotonic per release (derive from the
  `dashboard-v*` tag in the release workflow) or updates will never be
  offered. (Resolved in implementation: the workflow already passed
  `CURRENT_PROJECT_VERSION=$GITHUB_RUN_NUMBER`, which is monotonic.)

### Security requirements

- The appcast and archives must be served over HTTPS, and every archive
  must carry a valid EdDSA signature — Sparkle verifies before installing.
  A compromised feed or release asset therefore cannot silently push code
  execution without the signing key.
- The EdDSA **private key is the crown jewel**: whoever holds it can ship
  updates to every install. Generate it offline, keep the master copy off
  CI (password manager/hardware token), and give the release workflow a
  derived/use-limited copy only if unattended signing is required —
  preferably sign in the existing `Dashboard Release` workflow from a
  GitHub secret with tight branch/tag gating, accepting that concentrating
  the key in CI is a deliberate, documented tradeoff.
- Key rotation: publishing a new `SUPublicEDKey` requires shipping one
  release of the app signed with both keys' trust (dual-publish window),
  then dropping the old key. Plan rotation before it is urgent.
- Rollback: Sparkle 2 removed automated downgrades. Rollback means
  editing the appcast to point at the previous archive **and** re-releasing
  it with a higher `CFBundleVersion` (or accept that installed users stay
  on the bad build until a fixed higher build ships). Keep previous DMGs
  and their appcast items so this is a feed edit, not a rebuild.

### Recommendation

Adopt Sparkle when the next dashboard release is cut: add the Sparkle
package, `SUFeedURL`/`SUPublicEDKey`, check-for-updates UI item, tag-derived
version numbers, and an `appcast` generation step in the existing release
workflow. Estimated scope is a small, contained change; the risky part is
key custody, which the steps above bound.

## App Store / TestFlight

**Not feasible for the current architecture; do not pursue without a
product decision to change the app.**

- The Mac App Store requires the App Sandbox. The console's core value —
  launching `temper`, `gh`, and `npx` subprocesses and reading/writing
  `~/.config/temper/...` state and arbitrary checkouts — is exactly what
  the sandbox forbids. A sandboxed build would lose the pause/dispatch/
  assign/control panels.
- TestFlight has the same sandbox and review constraints as the store.
- Even setting sandbox aside, credential handling (GitHub/Linear tokens
  used by the CLI the app drives) invites MAS review friction for no
  distribution benefit: the audience is the maintainer's own machines and
  runners, already served by the notarized DMG.

Revisit only if the console is redesigned as a sandbox-compliant viewer
that talks to a local daemon instead of launching CLIs — a separate epic,
not a distribution toggle.

## Decision summary

| Channel | Verdict |
| --- | --- |
| Notarized DMG (current) | Keep as the canonical release artifact |
| Sparkle auto-update | Adopt at next dashboard release; key custody per above |
| App Store / TestFlight | Reject for current architecture |
