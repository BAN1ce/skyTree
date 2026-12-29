# syntax=docker/dockerfile:1
# Self-contained multi-stage build for the SkyTree broker used by the
# Docker Compose cluster. Build context must be the skyTree repo root.

# ---- Stage 1: build the web console (served by Go at /console on 9526) ----
FROM node:22 AS web
WORKDIR /web
COPY web/console/package.json web/console/package-lock.json ./
RUN npm ci
COPY web/console/ ./
RUN npm run build

# ---- Stage 2: build the statically linked Go binary ----
FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags='-w -s -extldflags "-static"' \
    -o /skytree ./cmd/main.go

# ---- Stage 3: runtime ----
FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    tzdata \
    wget \
    && rm -rf /var/lib/apt/lists/*

RUN groupadd -g 1001 skytree && \
    useradd -u 1001 -g skytree -s /bin/bash -m skytree

WORKDIR /app

COPY --from=build /skytree /app/skytree
# Console resources are read relative to the working dir: web/console/dist.
COPY --from=web /web/dist /app/web/console/dist
# Bundled default config; docker-compose bind-mounts an override at runtime.
COPY deploy/docker/config/skytree.cluster.yaml /app/config.yaml
COPY deploy/docker/config/dragonboat-soft-settings.json /app/dragonboat-soft-settings.json

RUN mkdir -p /app/data && \
    chmod +x /app/skytree && \
    chown -R skytree:skytree /app

USER skytree

# 1883: MQTT TCP | 9526: HTTP API + /console | 63001: Raft | 8091: cluster gRPC
EXPOSE 1883 9526 63001 8091

HEALTHCHECK --interval=30s --timeout=10s --start-period=10s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:9526/health || exit 1

ENTRYPOINT ["/app/skytree", "-config", "/app/config.yaml"]
