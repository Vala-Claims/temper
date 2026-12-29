# syntax=docker/dockerfile:1
# Lightweight temper image for local/container deploys (deploy/container/).
# Multi-stage: static Go binary on a small Alpine runtime (sh + git for the
# native agent's shell/git tools). External agent CLIs are intentionally not
# bundled — see README.md in this directory.

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /temper ./cmd/temper

FROM alpine:3.21
RUN apk add --no-cache ca-certificates git
COPY --from=build /temper /usr/local/bin/temper
ENV HOME=/root
WORKDIR /work
ENTRYPOINT ["temper"]
