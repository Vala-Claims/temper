#!/bin/sh
# Factory entrypoint: replicates spark's systemd user units inside the
# factory container (deploy/container/, compose profile "factory").
#
# Cadences mirror deploy/systemd/*.timer:
#   watch-prs      continuous (temper-pr-watch.service), writes $STATE
#   pr-dispatch    on $STATE change (temper-pr-review.path -> .service,
#                  the --apply path; spark's preview-only dispatch unit
#                  is folded into this single apply pass)
#   pr-merge       every 2m   (temper-pr-merge.timer)
#   pr-comment-fix every 5m   (temper-pr-comment-fix.timer)
#   pr-fix         every 5m   (temper-pr-fix.timer)
#   alerts         every 5m, only if vcto/alert-policy.json exists
#   workers health every 15m  (temper-worker-health.timer)
#   conductor      every 30m  (temper-conductor.timer, --triage --review --once)
#   triage sweep   hourly     (temper-triage.timer, --apply: writes
#                  criteria/assignee/Todo; preview by running manually)
#
# NEVER run this alongside spark: two writers on one repository.
set -u
umask 077
# Pass logs go to the container log; keep child processes off the TTY
# color-probing path (escape junk in logs) and give them no stdin.
export TERM=dumb

# Argument passthrough: `docker compose run factory <cmd...>` execs the
# command directly instead of starting the loop (e.g. the interactive
# `temper vcto linear connect --profile work` OAuth bootstrap). Without
# this, appended args were silently ignored and the loop started.
if [ "$#" -gt 0 ]; then
  exec "$@"
fi

REPO="${TEMPER_FACTORY_REPO:-Vala-Claims/temper}"
PROFILE="${TEMPER_LINEAR_PROFILE:-work}"
VCTO="/root/.config/temper/vcto"
STATE="$VCTO/pr-watch.json"
DB="$VCTO/vcto.db"
CFG="/root/.config/temper/temper.yaml"
WORKERS="$VCTO/workers.json"
TICK=30

# Conductor --triage and the triage sweep require a vcto.triage config
# section; without one they fail permanently (rc=1 every pass). Gate on
# the section's presence so the loop stays clean until triage is
# configured. (Unquoted $TRIAGE_FLAGS expansion below is intentional.)
TRIAGE_FLAGS=""
if grep -qE '^[[:space:]]+triage:' "$CFG" 2>/dev/null; then
  TRIAGE_FLAGS="--triage"
fi

# Conductor's review stage needs a completed Linear bootstrap. Without
# a token its OAuth bridge waits for authorization indefinitely, which
# wedges the sequential loop behind the conductor pass (no done line).
# Skip the pass until a tokens file exists; timeout is a backstop.
has_linear_token() {
  ls "$(dirname "$CFG")/linear-mcp/$PROFILE/mcp-remote-v1/"*_tokens.json >/dev/null 2>&1
}

# Seed the runtime worker inventory from the tracked example on first
# boot; the health pass rewrites workers.json in place thereafter.
if [ ! -f "$WORKERS" ] && [ -f "$VCTO/workers.example.json" ]; then
  cp "$VCTO/workers.example.json" "$WORKERS"
fi

log() { printf '%s [factory] %s\n' "$(date -u +%H:%M:%SZ)" "$*"; }

run_pass() {
  _name="$1"
  shift
  _start=$(date +%s)
  log "pass $_name start"
  if "$@" </dev/null ; then _rc=0; else _rc=$?; fi
  log "pass $_name done rc=$_rc dur=$(( $(date +%s) - _start ))s"
}

mkdir -p "$VCTO"
# Policy loaders require private (0600) policy files; git checkouts are
# 0644, so tighten at boot (bind-mounted files stay consistent).
chmod 600 "$VCTO"/pr-review.json "$VCTO"/pr-merge.json "$VCTO"/pr-fix.json \
  "$VCTO"/pr-comment-fix.json 2>/dev/null || log "WARNING: could not chmod policy files to 0600"
cd /work || { log "FATAL: /work is not the workspace mount"; exit 1; }

# GitHub credential helper + identity for agent fix pushes (pr-fix,
# comment-fix). gh reads GH_TOKEN from the environment.
if [ -n "${GH_TOKEN:-}" ]; then
  if gh auth setup-git >/dev/null 2>&1; then
    log "git credential helper configured via gh"
  fi
  if ! git config user.email >/dev/null 2>&1; then
    _login=$(gh api user -q .login 2>/dev/null || true)
    if [ -n "$_login" ]; then
      git config user.name "$_login"
      git config user.email "$_login@users.noreply.github.com"
      log "git identity set: $_login"
    fi
  fi
else
  log "WARNING: GH_TOKEN unset — GitHub passes will fail until it is set in deploy/container/.env"
fi

# Continuous PR watcher (restarted on exit).
watcher() {
  while true; do
    log "watch-prs starting (repo=$REPO)"
    temper vcto watch-prs --repo "$REPO" --interval "${TEMPER_PR_INTERVAL:-1m}" --state "$STATE" \
      || log "watch-prs exited rc=$?; restart in 30s"
    sleep 30
  done
}
watcher &
WATCHER_PID=$!
trap 'kill "$WATCHER_PID" 2>/dev/null; exit 0' INT TERM
trap 'kill "$WATCHER_PID" 2>/dev/null' EXIT

log "factory loop start repo=$REPO profile=$PROFILE tick=${TICK}s"
state_hash=""
next_merge=0
next_comment_fix=0
next_pr_fix=0
next_alerts=0
next_health=0
next_conductor=0
next_triage=0

while true; do
  now=$(date +%s)

  # Path-triggered dispatch: state checkpoint changed since last tick.
  # The watcher rewrites the checkpoint every poll (observed_at churn);
  # hash with that field stripped so dispatch fires on real changes only
  # (the semantics of spark's PathChanged unit).
  # --refresh-quota execs the `hermes` shim, which prints the snapshot
  # the host Hermes refreshes every 10m into the mounted vcto dir.
  if [ -f "$STATE" ]; then
    h=$(sed 's/"observed_at":"[^"]*"//' "$STATE" 2>/dev/null | sha256sum | cut -d' ' -f1)
    if [ -n "$h" ] && [ "$h" != "$state_hash" ]; then
      state_hash="$h"
      run_pass pr-dispatch temper vcto pr-dispatch --refresh-quota \
        --repo "$REPO" --checkout /work --state "$STATE" --workers "$WORKERS" \
        --db "$DB" --profile "$PROFILE" --policy "$VCTO/pr-review.json" \
        --apply --config "$CFG"
    fi
  fi

  if [ "$now" -ge "$next_merge" ]; then
    run_pass pr-merge temper vcto pr-merge --open --repo "$REPO" --db "$DB" \
      --policy "$VCTO/pr-merge.json" --apply --config "$CFG"
    next_merge=$((now + 120))
  fi

  if [ "$now" -ge "$next_comment_fix" ]; then
    run_pass pr-comment-fix temper vcto pr-comment-fix --open --repo "$REPO" \
      --checkout /work --db "$DB" --policy "$VCTO/pr-comment-fix.json" \
      --apply --config "$CFG"
    next_comment_fix=$((now + 300))
  fi

  if [ "$now" -ge "$next_pr_fix" ]; then
    run_pass pr-fix temper vcto pr-fix --repo "$REPO" --checkout /work \
      --db "$DB" --policy "$VCTO/pr-fix.json" --config "$CFG" --apply
    next_pr_fix=$((now + 300))
  fi

  if [ -f "$VCTO/alert-policy.json" ] && [ "$now" -ge "$next_alerts" ]; then
    run_pass alerts temper vcto alerts --repo "$REPO" --state "$STATE" \
      --db "$DB" --policy "$VCTO/alert-policy.json" --apply
    next_alerts=$((now + 300))
  fi

  if [ "$now" -ge "$next_health" ]; then
    run_pass workers-health temper vcto workers health --once \
      --workers "$WORKERS" --valid-for 30m
    next_health=$((now + 900))
  fi

  if [ "$now" -ge "$next_conductor" ]; then
    if has_linear_token; then
      run_pass conductor timeout 600 temper vcto conductor $TRIAGE_FLAGS --review --once \
        --profile "$PROFILE" --config "$CFG" --db "$DB" --repo "$REPO"
    else
      log "pass conductor skipped (no Linear token; run the oauth bootstrap)"
    fi
    next_conductor=$((now + 1800))
  fi

  if [ -n "$TRIAGE_FLAGS" ] && [ "$now" -ge "$next_triage" ]; then
    run_pass triage-sweep timeout 900 temper vcto triage sweep --apply \
      --profile "$PROFILE" --config "$CFG" --db "$DB"
    next_triage=$((now + 3600))
  fi

  sleep "$TICK"
done
