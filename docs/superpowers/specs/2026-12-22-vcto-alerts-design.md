# VAL-5076: Unattended VCTO alerts

Run `temper vcto alerts` independently of the workers and merge scanner. Supply an example user timer (five minutes) rather than adding network calls to the conductor. A stalled conductor cannot report its own failure. A local timer cannot detect loss of the whole host.

## Evidence and thresholds

- Read the existing merge gate in preview, with the operator's merge policy. Track continuous blocking by repository, PR and head. Prefer an actionable stale change request over a duplicate generic blocked alert. Default threshold: 30 minutes since the first observed block, configurable. A successful clear or a new head resets the clock. Do not use PR creation time as a proxy.
- Report failed or timed-out PR workers and failed main deployment runs in a configurable recent window (default 24 hours). Include the Temper run ID or GitHub Actions link and the PR link when available. Scope all reads to the enrolled repository.
- Report expired dispatch leases, over-age held claims (default 30 minutes), and unresolved merge attempts past the grace period. Never release a claim or retry a merge.
- Detect stalled scans after ten minutes by default. Record successful polls separately from change notifications. The watcher does not rewrite its checkpoint on quiet polls; touching that checkpoint would also wake dispatch. A successful scan with no open PRs is healthy. Missing or corrupted data is reported explicitly, not treated as recovery.

## Operator control and delivery

Default preview emits JSON without sending messages, requiring tokens, or writing the ledger. It shows newly observed conditions separately from alerts that are due. Apply requires an explicit repository-scoped private policy, configured destination IDs and environment credentials. Only apply records first observations and clear transitions. Neither the timer nor live delivery is enabled by shipping code.

Claim each incident and destination atomically in the shared SQLite ledger. Keep the same key across repeated scans and changing elapsed times. A verified recovery allows a later recurrence to notify again. Reuse Slack post/permalink verification. Check Telegram's response for the expected chat and message ID. Reject redirects, avoid logging credentials, and send only controlled fields, not arbitrary PR text. Keep uncertain delivery claims visible for inspection rather than blindly retrying. Failure at one destination must not duplicate a successful send at the other.

## Verification

Use synthetic GitHub and run-store data, a test clock, a temporary ledger and local HTTP fixtures. Exercise threshold boundaries, idle polls, stale/missing heartbeats, source failure, repository isolation, recovery and recurrence, concurrent scans, partial delivery, redaction, and read-only preview. Run focused race tests, full Go tests, vet, and CLI build. Do not send real alerts or change production timers without approval.
