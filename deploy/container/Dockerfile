# syntax=docker/dockerfile:1
# Lightweight temper image for local/container deploys (deploy/container/).
# Multi-stage: static Go binary on a small Alpine runtime (sh + git for the
# native agent's shell/git tools), plus the opencode CLI (musl build) so
# temper's existing opencode agent works in-container. Other external agent
# CLIs are intentionally not bundled — see README.md in this directory.

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /temper ./cmd/temper

# OpenCode CLI (musl; the glibc tarball will not run on Alpine). Pinned to
# the version this deploy was verified against; bump deliberately.
FROM alpine:3.21 AS opencode
ARG OPENCODE_VERSION=v2.6.7
ARG TARGETARCH
RUN wget -qO- "https://github.com/anomalyco/opencode/releases/download/${OPENCODE_VERSION}/opencode-linux-${TARGETARCH}-musl.tar.gz" \
      | tar xz -C /tmp \
 && install -m 0755 "$(find /tmp -name opencode -type f | head -n1)" /opencode-bin

FROM alpine:3.21 AS lightweight
# libstdc++: the opencode musl binary links it dynamically.
RUN apk add --no-cache ca-certificates git libstdc++
COPY --from=build /temper /usr/local/bin/temper
COPY --from=opencode /opencode-bin /usr/local/bin/opencode
ENV HOME=/root
WORKDIR /work
ENTRYPOINT ["temper"]

# Codex CLI (musl). Pinned to the host-verified version; bump deliberately.
FROM alpine:3.21 AS codex
ARG CODEX_TAG=rust-v0.180.0
ARG TARGETARCH
RUN case "${TARGETARCH}" in \
      amd64) ARCH=x86_64 ;; \
      arm64) ARCH=aarch64 ;; \
      *) echo "unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac \
 && wget -qO- "https://github.com/openai/codex/releases/download/${CODEX_TAG}/codex-${ARCH}-unknown-linux-musl.tar.gz" \
      | tar xz -C /tmp \
 && install -m 0755 "$(find /tmp -name "codex-${ARCH}-unknown-linux-musl" -type f | head -n1)" /codex-bin

# GitHub CLI. Pinned to the host-verified version; bump deliberately.
FROM alpine:3.21 AS gh
ARG GH_VERSION=2.108.0
ARG TARGETARCH
RUN wget -qO- "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz" \
      | tar xz -C /tmp \
 && install -m 0755 "$(find /tmp -path '*/bin/gh' -type f | head -n1)" /gh-bin

# Factory image: the lightweight runtime plus everything spark's systemd
# factory needs in-container — gh (PR ops), codex (worker), Node/npx (Linear
# MCP bridge), and the Go toolchain (pr-fix/comment-fix verify scripts).
# The entrypoint replicates the systemd timers; see
# entrypoint-factory.sh and README.md ("Factory mode").
FROM lightweight AS factory
RUN apk add --no-cache nodejs npm libstdc++
COPY --from=build /usr/local/go /usr/local/go
COPY --from=codex /codex-bin /usr/local/bin/codex
COPY --from=gh /gh-bin /usr/local/bin/gh
COPY deploy/container/entrypoint-factory.sh /usr/local/bin/temper-factory
# `hermes` shim: prints the host-refreshed quota snapshot (see
# hermes-shim.sh). The real Hermes CLI is a host macOS binary.
COPY deploy/container/hermes-shim.sh /usr/local/bin/hermes
RUN chmod 0755 /usr/local/bin/temper-factory /usr/local/bin/hermes
ENV PATH="/usr/local/go/bin:${PATH}"
# mcp-remote's OAuth callback binds 127.0.0.1:22227 in-container.
# EXPOSE documents the port. The compose `oauth` service uses host
# networking for the one-off bootstrap so the host browser redirect
# reaches that loopback listener directly (see README).
EXPOSE 22227
ENTRYPOINT ["/bin/sh", "/usr/local/bin/temper-factory"]
