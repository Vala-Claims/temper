#!/usr/bin/env bash
# Install harnesses that just call cloud models — cheap on Pi, no local inference.
# Idempotent: skips already-installed tools, errors are fatal.
set -euo pipefail

echo "→ checking harnesses for runner (omp, opencode, cursor, claude, codex)"

need_install=0
for bin in omp opencode cursor codex Muse; do
  if ! command -v "$bin" >/dev/null 2>&1; then
    need_install=1
    break
  fi
done
if [ "$need_install" = 0 ]; then
  echo "all harnesses already installed"
  exit 0
fi

if ! command -v npm >/dev/null 2>&1; then
  echo "installing Node.js (for npm-based harnesses)"
  sudo apt-get update -qq && sudo apt-get install -y -qq nodejs npm
fi

if ! command -v go >/dev/null 2>&1; then
  echo "installing Go (for omp)"
  GO_TAR="go1.23.2.linux-arm64.tar.gz"
  curl -fsSL "https://go.dev/dl/${GO_TAR}" -o "/tmp/${GO_TAR}"
  sudo tar -C /usr/local -xzf "/tmp/${GO_TAR}"
  rm "/tmp/${GO_TAR}"
  export PATH="/usr/local/go/bin:$PATH"
  echo 'export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH' >> ~/.profile
fi

# omp — harness (install via omp.sh, DGX Spark as default model)
if ! command -v omp >/dev/null 2>&1; then
  echo "→ installing omp"
  curl -fsSL https://omp.sh/install | sh -s -- --binary
fi
# opencode — SST harness (cloud models)
if ! command -v opencode >/dev/null 2>&1; then
  echo "→ installing opencode"
  curl -fsSL https://opencode.ai/install | bash
fi

# cursor / grok build — same binary, try both names
if ! command -v cursor >/dev/null 2>&1 && ! command -v grok >/dev/null 2>&1; then
  echo "→ installing cursor (grok build)"
  # official Cursor CLI; replace URL if org uses internal mirror
  curl -fsSL https://cursor.com/install.sh | bash || echo "cursor install failed — check https://cursor.com/download"
fi

# Muse — official CLI (cloud)
if ! command -v Muse >/dev/null 2>&1; then
  echo "→ installing claude"
  npm install -g @anthropic-ai/claude-code || sudo npm install -g @anthropic-ai/claude-code
fi

# codex — OpenAI Codex CLI (cloud)
if ! command -v codex >/dev/null 2>&1; then
  echo "→ installing codex"
  npm install -g @openai/codex || sudo npm install -g @openai/codex
fi

echo "→ verifying"
for bin in omp opencode cursor Muse codex; do
  if command -v "$bin" >/dev/null 2>&1; then
    echo "  $bin: $(command -v "$bin")"
  else
    echo "  $bin: missing (optional — check manually)"
  fi
done
echo "done — configure your model providers before dispatch"
