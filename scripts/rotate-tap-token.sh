#!/usr/bin/env bash
# Rotate the Homebrew tap token and prove the rotation landed.
#
# The new token must already exist. Create it at
#   https://github.com/settings/personal-access-tokens/new
# with the resource owner set to the account that owns the tap, the
# repository limited to the tap, and Contents set to read and write.
#
# The token is read from the prompt and is never printed, logged, or stored
# on disk. It is sent straight to GitHub as a repository secret.
#
# Usage: rotate-tap-token.sh [repo] [tap-repo]
set -euo pipefail

repo="${1:-Vala-Claims/temper}"
tap="${2:-james-see/homebrew-tap}"

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

printf 'Paste the new fine-grained token (input hidden): ' >&2
# A piped token may not end in a newline, and read reports EOF as failure.
read -r -s token || true
if [ -z "$token" ]; then
  echo "no token supplied" >&2
  exit 2
fi

echo "Auditing the new token..." >&2
"$here/audit-tap-token.sh" "$tap" "$token" >&2

verdict=$("$here/audit-tap-token.sh" "$tap" "$token" | awk '/^verdict:/ {print $2}')
if [ "$verdict" != "scoped" ]; then
  echo "Refusing to store a token whose verdict is '$verdict'." >&2
  echo "It must be a fine-grained PAT limited to $tap." >&2
  exit 1
fi

echo "Storing the secret..." >&2
printf '%s' "$token" | gh secret set TAP_TOKEN -R "$repo"

echo "Verifying through Actions..." >&2
gh workflow run audit-tap-token.yml -R "$repo" -f "tap_repo=$tap" >&2
echo "Dispatched the audit workflow. Check the run summary in Actions." >&2
echo "Revoke the old token in the token settings page once the audit reads one repository." >&2