#!/bin/sh
# `hermes` shim for the factory container.
#
# Temper execs `hermes quota status [--cached] --json [--max-age N]` for
# dispatch and conductor quota decisions; the real Hermes CLI is a macOS
# binary that cannot run in this Linux image. Instead, host Hermes
# (already authenticated) writes its quota JSON snapshot into the
# bind-mounted vcto dir every 10 minutes (launchd job
# com.vala.temper-hermes-quota on the host), and this shim prints it.
# Temper enforces its own freshness bound (snapshots >=15m old are
# rejected), so a stale file fails closed exactly like a stale cache.
QUOTA_FILE="/root/.config/temper/vcto/hermes-quota.json"

case " $* " in
  *" quota status "*)
    if [ -f "$QUOTA_FILE" ]; then
      cat "$QUOTA_FILE"
      exit 0
    fi
    echo "hermes shim: quota snapshot missing at $QUOTA_FILE (host refresh not running?)" >&2
    exit 1
    ;;
esac

echo "hermes shim: unsupported invocation: $*" >&2
exit 127
