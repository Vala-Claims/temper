---
name: temper-ticket
description: Use to do the next Temper Linear ticket end to end: pick, worktree, implement, test, PR, merge, close, runner update.
version: 0.1.0
author: James Campbell
---

# Temper ticket

One flow, every ticket. Host names, accounts, and quotas never belong in this public repo — keep them in private ops notes.

## 1. Pick

- Use the `linear_*` tools only. No Linear API calls, no `linear.env`, no `createAsUser`.
- List the `Temper` project, states `unstarted`/`started`/`backlog`/`triage`, assignee `me`.
- Next = lowest identifier not merged (check `git log --all` for `VAL-` before trusting the list). Skip tickets whose acceptance needs a host that is unreachable here (SSH host-key failure = dead).
- Read the ticket's evidence lines and verify them at current `HEAD` before acting.

## 2. Isolate

- `ovnfs new --name val-<n>-<slug>` (or fast-forward a leftover checkout to `origin/main` first), then `git checkout -b feat/val-<n>-<slug>`.
- Never edit on `main`. Inherited untracked files (`docs/EVALUATION.md`, `repo-charts/`) stay unstaged and untouched.
- Move the ticket to `In Progress` (`expectedStateName: Todo`).

## 3. Implement

- Read the code the ticket names; reuse existing types/helpers. `gofmt` only touched files.
- Tests live next to the code, table-driven where it fits. Run the scoped packages first, `go test ./...` + `go vet ./...` only at the end.
- Docs: update the existing README/USER_GUIDE section for user-facing behaviour; record "no docs needed" in the PR otherwise.

## 4. Publish

- Follow `.agents/skills/cpr/SKILL.md`: stage only the ticket's files, commit, `git push -u origin HEAD`, ready-for-review PR, `Closes VAL-<n>` only when acceptance criteria are met.
- Verify PR URL, base, head SHA. Report CI and review state separately.

## 5. Merge (only when asked)

- Verify CI green on the exact head, then `gh pr merge <n> --merge --delete-branch`.
- Verify `gh pr view` shows MERGED and `origin/main` contains the merge commit. Clean the local branch; leave the ovnfs checkout alone if the branch is checked out there.

## 6. Close and update the runner

- Re-check the ticket: if still `In Progress`, move to `Done`.
- On the always-on runner only (not other machines): cross-build `GOOS=linux GOARCH=arm64 go build -o temper-linux-arm64 ./cmd/temper`, `scp` to `~/.local/bin/temper.new`, `mv` the old binary aside, `mv` the new one in, `git -C ~/p/temper pull --ff-only origin main`, verify `temper version` and `git log -1`.
- Restart long-lived units so they exec the new binary (`systemctl --user restart temper-pr-watch.service`); timers need no restart. Confirm the new PID's `/proc/<pid>/exe` and start time.
