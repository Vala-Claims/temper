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

FROM alpine:3.21
# libstdc++: the opencode musl binary links it dynamically.
RUN apk add --no-cache ca-certificates git libstdc++
COPY --from=build /temper /usr/local/bin/temper
COPY --from=opencode /opencode-bin /usr/local/bin/opencode
ENV HOME=/root
WORKDIR /work
ENTRYPOINT ["temper"]
