# TemperDashboard release

How to build, sign, notarize, and publish a `Temper.app` DMG.

## Prerequisites (one-time, human)

All five Apple secrets live in this repository's Actions secrets
(`gh secret set NAME`, prompted interactively so nothing lands in shell
history), plus the Sparkle Ed25519 private key below:

| Secret | Source |
| --- | --- |
| `APPLE_DEVELOPER_ID_CERT_BASE64` | The exported `.p12`, base64 encoded. Keychain Access → My Certificates → select `Developer ID Application: James Campbell (529AKJCKRC)` **and** its private key → Export 2 items… |
| `APPLE_DEVELOPER_ID_CERT_PASSWORD` | The passphrase you set during that export |
| `APPLE_ID` | Your Apple Developer account email |
| `APPLE_ID_APP_PASSWORD` | [appleid.apple.com](https://appleid.apple.com/) → Sign-In Security → App-Specific Passwords → generate one (e.g. `temper-notarytool`) |
| `APPLE_TEAM_ID` | `529AKJCKRC` |
| `SPARKLE_ED_PRIVATE_KEY` | Exported Sparkle Ed25519 private key (see "Sparkle auto-update" below) |

Four of the five are already set for this repository. `APPLE_ID_APP_PASSWORD`
is the one that cannot be derived: an app-specific password is generated only
in the browser and is never readable from GitHub. Generate it, then:

```bash
gh secret set APPLE_ID_APP_PASSWORD -R Vala-Claims/temper
```

The workflow fails with a clear message when it is missing, rather than
failing midway through notarization.

To refresh the certificate after it expires, export the identity again and
replace both certificate secrets together — the passphrase must match the
export:

```bash
security export -k ~/Library/Keychains/login.keychain-db -t identities \
  -f pkcs12 -o /tmp/temper-dev-id.p12 -P "<new passphrase>"
base64 -i /tmp/temper-dev-id.p12 | gh secret set APPLE_DEVELOPER_ID_CERT_BASE64 -R Vala-Claims/temper
gh secret set APPLE_DEVELOPER_ID_CERT_PASSWORD -R Vala-Claims/temper --body "<new passphrase>"
rm -f /tmp/temper-dev-id.p12
```

Notes:

- The **Developer ID Application** certificate is required — not
  `Apple Distribution` (App Store only, cannot notarize a standalone DMG).
- The temporary keychain on the CI runner uses a random password generated
  per run; it is never a secret and is deleted `if: always()`.
- Rotating the `.p12`? Re-export from Keychain Access and re-run the
  `APPLE_DEVELOPER_ID_CERT_BASE64` / `_PASSWORD` sets. Rotating the
  app-specific password? Generate a new one and update
  `APPLE_ID_APP_PASSWORD`.

## Cutting a release

```bash
# 1. Land the changes on main, tests green
git checkout main && git pull

# 2. Tag: the workflow only fires on dashboard-v*
git tag dashboard-v0.1.0
git push origin dashboard-v0.1.0
```

The `Dashboard Release` workflow then:

1. Imports the Developer ID cert into an ephemeral keychain
2. Regenerates `desktop/TemperDashboard.xcodeproj` with XcodeGen (the
   `.xcodeproj` is not committed)
3. Archives + signs the app with `Developer ID Application: James Campbell (529AKJCKRC)`
   and `DEVELOPMENT_TEAM=529AKJCKRC`, verifying with `codesign --verify --deep --strict`
4. Submits to Apple via `notarytool submit --wait`, staples the ticket,
   and re-verifies with `spctl -a -t exec`
5. Builds a DMG, signs it, notarizes it, staples it, writes a `.sha256`
6. Generates a signed Sparkle `appcast.xml` for the DMG (Ed25519)
7. Attaches DMG, `.sha256`, and `appcast.xml` to a GitHub release
8. Deletes the ephemeral keychain regardless of outcome

Monitor:

```bash
gh run list --workflow "Dashboard Release" --limit 1
gh run watch <RUN_ID> --exit-status
gh release view dashboard-v0.1.0
```

## Verifying a downloaded DMG

```bash
shasum -a 256 TemperDashboard-0.1.0.dmg          # compare to .sha256
xcrun stapler validate "Temper.app"      # ticket stapled
spctl -a -vv -t exec "Temper.app"        # Gatekeeper accepts
```

A first launch on a clean machine must not show a quarantine warning. If it
does, the notarization or stapling step failed — check the workflow log for
the `notarytool` submission ID.

## Local builds (unchanged)

Local development still uses ad-hoc signing (`CODE_SIGN_IDENTITY: '-'` in
`desktop/project.yml`). No secrets needed:

```bash
cd desktop && xcodegen generate
xcodebuild -project TemperDashboard.xcodeproj -scheme TemperDashboard build
```

## Sparkle auto-update

Implemented for VAL-5425 (decision record: [DASHBOARD_UPDATES.md](DASHBOARD_UPDATES.md)).

- **Feed:** `SUFeedURL` in `desktop/Info.plist` points at
  `https://github.com/Vala-Claims/temper/releases/latest/download/appcast.xml`
  — a rolling asset on the latest `dashboard-v*` release. The release
  workflow regenerates it per release from that release's DMG only.
- **Signing:** `SUPublicEDKey` in `desktop/Info.plist` verifies every
  enclosure's `sparkle:edSignature`. The matching private key lives in
  the maintainer's login keychain (Sparkle `generate_keys`), with an
  export at `~/.config/temper/sparkle-ed25519-private.key` (mode 600) —
  back that export up into a password manager, then delete the file.
  CI signs from the `SPARKLE_ED_PRIVATE_KEY` secret.
- **Versioning:** Sparkle compares `CFBundleVersion`. The workflow
  already derives `MARKETING_VERSION` from the tag and
  `CURRENT_PROJECT_VERSION` from the run number (monotonic), so updates
  are offered correctly. Do not ship a release with a lower run number
  than an installed build — run numbers only grow, so this is automatic.
- **Check UI:** app menu → *Check for Updates…*; launch checks follow
  Sparkle's prompt-on-first-launch flow.
- **Rollback:** Sparkle 2 has no automated downgrade. Edit the release's
  `appcast.xml` to point at the previous DMG **re-released with a higher
  `CURRENT_PROJECT_VERSION`** (a re-tag/re-run with a fresh run number),
  or ship a fixed higher build. Previous DMGs stay on their GitHub
  releases.
- **Rotation:** generate a new keypair, ship one release whose app
  trusts both keys during the transition (dual-publish window), then
  drop the old `SUPublicEDKey`. Plan this before the key is urgent.

## Out of scope

- App Store distribution (TestFlight / MAS entitlements)

See [DASHBOARD_UPDATES.md](DASHBOARD_UPDATES.md) for the VAL-5090
evaluation of Sparkle auto-update and App Store feasibility.