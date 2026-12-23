#!/usr/bin/env bash
# Audit a Homebrew tap token without revealing it.
#
# Reports the token class, its OAuth scopes, how many repositories it can
# read, and whether it can push to the target tap. A token that can read far
# more than the tap is too broad for a release workflow.
#
# Usage: audit-tap-token.sh <expected-repo-owner/name> [token]
# The token is read from the second argument or from stdin. It is never
# printed, logged, or written anywhere.
set -euo pipefail

expected="${1:-}"
token="${2:-}"
if [ -z "$token" ]; then
  # A piped token may not end in a newline, and read reports EOF as failure.
  read -r -s token || true
fi
if [ -z "$token" ]; then
  echo "no token supplied" >&2
  exit 2
fi

api="https://api.github.com"
scheme="Bearer"
auth="Authorization: ${scheme} ${token}"

class="unknown"
case "$token" in
  github_pat_*) class="fine-grained-pat" ;;
  ghp_*)        class="classic-pat" ;;
  gho_*)        class="oauth-app-token" ;;
  ghu_*)        class="oauth-user-to-server" ;;
  ghs_*)        class="oauth-server-to-server" ;;
esac

headers=$(mktemp)
trap 'rm -f "$headers"' EXIT

curl -sS -D "$headers" -o /dev/null \
  -H "$auth" \
  -H "Accept: application/vnd.github+json" \
  "$api/user" || true

scopes=$(awk 'BEGIN{IGNORECASE=1} /^x-oauth-scopes:/ {sub(/^[^:]*: */, ""); print}' "$headers" | tr -d '\r')
status=$(awk '/^HTTP\// {code=$2} END {print code}' "$headers")

echo "token_class: $class"
echo "api_status: ${status:-unknown}"
echo "oauth_scopes: ${scopes:-none}"

# How many repositories can this token read? A fine-grained PAT limited to
# one repository reads one.
count=$(curl -sS -H "$auth" -H "Accept: application/vnd.github+json" \
  "$api/user/repos?per_page=100&affiliation=owner,collaborator,organization_member" 2>/dev/null \
  | grep -c '"full_name"' || true)
echo "readable_repos: ${count:-0}"

if [ -n "$expected" ]; then
  repo_json=$(curl -sS -H "$auth" -H "Accept: application/vnd.github+json" \
    "$api/repos/$expected" 2>/dev/null || echo '{}')
  if printf '%s' "$repo_json" | grep -q '"full_name"'; then
    echo "target_repo_reachable: yes"
  else
    echo "target_repo_reachable: no"
  fi
  push=$(printf '%s' "$repo_json" | python3 -c '
import json,sys
try:
    p = json.load(sys.stdin).get("permissions") or {}
except Exception:
    p = {}
print("true" if p.get("push") else ("false" if "push" in p else "unknown"))
')
  echo "target_repo_push: $push"
fi

if [ "$class" = "fine-grained-pat" ]; then
  echo "verdict: scoped"
elif [ "${count:-0}" -gt 3 ]; then
  echo "verdict: too-broad"
else
  echo "verdict: unknown-review"
fi