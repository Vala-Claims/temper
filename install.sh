#!/usr/bin/env bash
# Install or update Temper from its public Go module.
set -euo pipefail
if ! command -v go >/dev/null 2>&1; then
    echo 'Go 1.25 or newer is required: https://go.dev/dl/' >&2
    exit 1
fi
go install github.com/Vala-Claims/temper/cmd/temper@latest
bin=$(go env GOBIN)
if [[ -z "$bin" ]]; then
    path=$(go env GOPATH)
    bin="${path%%:*}/bin"
fi
printf 'Installed %s/temper. Add %s to PATH, then run temper --help.\n' "$bin" "$bin"
