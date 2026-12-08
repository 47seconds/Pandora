# Layers are ordered so a rebuild only redoes what changed:
#   go.mod/go.sum changed -> download + precompile deps (slow: modernc.org/sqlite is C transpiled to Go)
#   Go code changed       -> compile Pandora only (deps come from the cached layer)
#   UI / tests changed    -> no Go work at all: static/ and sources/ are copied straight into the final image
# The precompiled deps live in an image layer, not only a BuildKit cache mount, so they survive
# `docker builder prune` and can be reused from a registry cache.

# Builder stage
FROM golang:1.26-alpine AS builder
ENV CGO_ENABLED=0 GOOS=linux
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
# Precompile the heavy dependencies once per go.mod/go.sum change. Same flags as the final build
# (-trimpath, CGO off) so the final `go build` reuses them from GOCACHE.
RUN go build -trimpath modernc.org/sqlite github.com/gin-gonic/gin github.com/golang-jwt/jwt/v5
# Only Go sources: editing the dashboard or test definitions does not invalidate this layer.
COPY main.go ./
COPY services ./services
RUN go build -trimpath -ldflags="-s -w" -o pandora .

# Final stage (pinned: `latest` would re-pull and re-run apk whenever it moves)
FROM alpine:3.22
# docker-cli: tests run PR code through the host's Docker (the socket is mounted in docker-compose.yml)
RUN apk add --no-cache ca-certificates tzdata docker-cli
RUN addgroup -S appgroup && adduser -S appuser -G appgroup && mkdir /data && chown appuser:appgroup /data
USER appuser
WORKDIR /app
COPY --from=builder /app/pandora .
# Changes most often go last: tests, then the dashboard (no build step, served at /dashboard/ via PANDORA_STATIC_DIR)
COPY sources ./sources
COPY static ./static
ENV PANDORA_ADDR=:8847 PANDORA_DB_PATH=/data/pandora.db
VOLUME /data
EXPOSE 8847
CMD ["./pandora"]
