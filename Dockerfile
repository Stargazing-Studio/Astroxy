# syntax=docker/dockerfile:1.7
#
# Astroxy multi-stage Docker build.
#
# Stage 1 (web): builds the Next.js static export (web/out) and mirrors it into
#                internal/web/dist so the Go embed directive picks it up.
# Stage 2 (build): compiles the Go binary with -tags dist (SPA embedded).
# Stage 3 (runtime): minimal Alpine image shipping only the binary + default config.
#
# The dist binary is fully self-contained: the SPA is embedded by //go:embed, so
# the runtime image needs no extra static assets. CGO is disabled for a fully
# static binary compatible with distroless/alpine.

# --- Stage 1: frontend -------------------------------------------------------
FROM node:22-alpine AS web
WORKDIR /src/web
# Install deps first to leverage Docker layer caching.
COPY web/package.json web/package-lock.json* ./
RUN npm ci --no-audit --no-fund
# Copy the rest of the frontend sources and build the static export.
COPY web/ ./
RUN npm run build
# Mirror web/out into the Go embed path expected by the dist build.
RUN mkdir -p /src/internal/web/dist && cp -r /src/web/out/. /src/internal/web/dist/

# --- Stage 2: Go binary ------------------------------------------------------
FROM golang:1.26-alpine AS build
WORKDIR /src

# Git is required by some go module tooling; ca-certificates for HTTPS fetches.
RUN apk add --no-cache git ca-certificates

# Cache modules: copy go.mod/go.sum first and download deps.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

# Copy the rest of the source (excluding the prebuilt web/dist — it comes from
# the web stage below).
COPY . .
# Overlay the freshly built SPA onto the embed path.
COPY --from=web /src/internal/web/dist ./internal/web/dist

# Pure static binary: CGO off, no OS-specific linkage. -trimpath strips local
# paths from the binary for reproducibility.
ENV CGO_ENABLED=0 GOOS=linux GOFLAGS=-trimpath
ARG VERSION=0.2.0-dev
ARG REVISION=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -tags dist \
    -ldflags "-s -w -X main.version=${VERSION} -X github.com/Stargazing-Studio/Astroxy/internal/api.version=${VERSION} -X github.com/Stargazing-Studio/Astroxy/internal/api.build=${REVISION}" \
    -o /out/astroxy ./cmd/astroxy

# --- Stage 3: runtime --------------------------------------------------------
FROM alpine:3.20 AS runtime
# wget is used by the healthcheck; ca-certificates for outbound HTTPS probes
# (the checker fetches speedtest/echo endpoints over HTTPS). tzdata so the
# container logs in the local zone instead of UTC when TZ is set.
RUN apk add --no-cache ca-certificates wget tzdata && \
    addgroup -S astroxy && adduser -S -G astroxy astroxy

WORKDIR /app
# The binary (SPA embedded).
COPY --from=build /out/astroxy /app/astroxy
# Configs baked in. config.docker.yaml is the container-flavoured config used by
# docker-compose.yml: it differs from config.yaml only in the entry listener
# block (bind_address 0.0.0.0 + allow_lan true so Docker's DNAT can reach the
# published 8081/1080 ports, plus a non-empty placeholder auth_token so that
# broader bind does not ship an open proxy). Both files land in /app/configs so
# the astroxy-config named volume seeds them together on first start.
COPY internal/config/templates/config.yaml /app/configs/config.yaml
COPY internal/config/templates/config.docker.yaml /app/configs/config.docker.yaml

# Data directory for the bbolt store + downloaded MMDBs / IP-quality DBs.
RUN mkdir -p /app/data && chown -R astroxy:astroxy /app

USER astroxy
EXPOSE 8090
# The entry listener ports (HTTP CONNECT + SOCKS5). Override via config.
EXPOSE 8081 1080

# healthcheck: probe the public /api/health endpoint. Try HTTPS first (with
# --no-check-certificate, since a standalone-TLS deployment uses an operator/
# self-signed cert wget won't trust by name) then fall back to HTTP. The
# default/recommended deployment serves HTTP-internal behind a reverse proxy
# (cert_file/key_file empty); standalone TLS (both set) is the only path to
# the Secure cookie flag and would otherwise report unhealthy forever. wget
# --spider checks the HTTP status without saving the body; a 2xx on either
# scheme means the API is up.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- --no-check-certificate --spider https://127.0.0.1:8090/api/health 2>/dev/null || wget -qO- --spider http://127.0.0.1:8090/api/health || exit 1

ENTRYPOINT ["/app/astroxy"]
# Bare-image default (host/dev flavour). docker-compose.yml overrides this with
# `-config /app/configs/config.docker.yaml`, whose entry listener binds
# 0.0.0.0 + allow_lan so the published 8081/1080 ports are reachable; keep
# that flag when running the image directly with a bridge network.
CMD ["-config", "/app/configs/config.yaml"]
