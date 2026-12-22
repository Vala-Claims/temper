---
name: cpr
description: Use when asked to commit, push, and open a Temper PR.
version: 0.1.0
author: James Campbell, Hermes Agent
---

# CPR

Temper `/cpr` workflow. This skill publishes a PR; it does not grant merge authorization.

## When to Use

Use when the user says `/cpr` or asks to commit, push, and open a PR for Temper.

## Workflow

1. Inspect the current branch, upstream, remote, status, and final diff. Stage only the requested changes and any related plan intended for version control. Leave unrelated work, private notes, credentials, and environment files untouched.
2. Assess user-facing impact. Update the existing README or relevant docs for changes to commands, behavior, installation, or onboarding. For UI changes, check accessibility and include screenshots when useful. If no docs or customer-facing assets need updates, record why in the PR.
3. Run `go test ./...` and `go vet ./...` for Go changes; run targeted race tests or smoke tests where relevant. Reuse recent results from the same code rather than repeating them. State which checks ran and any gaps. Do not skip hooks.
4. Commit with a concise repo-style message using the contributor’s [Git defaults](../../../AGENTS.md#git-signing-and-authorization). Push the current feature branch using `git push -u origin HEAD` if it has no upstream. Do not amend, force-push, or push directly to `main` as a workaround.
5. With `gh`, look for a PR from the current branch before creating one. Open a ready-for-review PR unless a draft was requested. Include the summary, tests, docs/user impact, risks, manual validation, and plan reference where applicable. Use `Refs #N` for partial work and closing keywords only when the issue's acceptance criteria are met.
6. Where the repository has an existing Slack review subscription, verify delivery by finding the exact PR link in its configured channel. Reuse the existing review thread, follow the channel's mention rules, and use the message permalink as the receipt. Report a pending or unavailable Slack handoff separately from GitHub reviewer assignment. Formal reviews belong on the current head in GitHub.
7. Verify the PR URL, base branch, and head SHA. Report CI and review state separately. If the user also asked to merge, verify CI for that exact head and honor the repository's live review rules. Using an existing admin bypass requires explicit approval for this PR; never modify protections to get a merge through. Verify the remote merge before reporting it.
