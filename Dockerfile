# --- Build stage ---
FROM golang:1.27.4-alpine AS builder

# Package sources. Override them to build behind a mirror.
ARG ALPINE_MIRROR=https://dl-cdn.alpinelinux.org/alpine
ARG GOPROXY=https://proxy.golang.org,direct

RUN sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${ALPINE_MIRROR}|" /etc/apk/repositories && \
    apk add --no-cache git

WORKDIR /src

# Cache dependencies
COPY server/go.mod server/go.sum ./server/
RUN cd server && go mod download

# Copy server source
COPY server/ ./server/

# Build all binaries in one go invocation so shared packages compile once and in
# parallel. The Go build cache lives in a BuildKit cache mount, so it persists
# across builds on the same builder even though changes to server/ sources or the
# VERSION build-arg invalidate this layer. Modules stay in the go mod download
# layer above (no cache mount there): GHA layer caching in the release workflow
# does not save cache mounts, so mounting the module cache would make CI
# re-download every module on each run.
#
# One -ldflags for all binaries: -X is a no-op for binaries that don't declare
# main.version / main.commit / main.date (only cmd/server and cmd/multica do).
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
RUN --mount=type=cache,target=/root/.cache/go-build \
    cd server && CGO_ENABLED=0 go build \
      -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
      -o bin/ \
      ./cmd/server ./cmd/multica ./cmd/migrate ./cmd/maintenance \
      ./cmd/backfill_task_usage_hourly ./cmd/backfill_codex_usage_cache \
      ./cmd/agent_secrets ./cmd/rekey_secrets ./cmd/reset_two_factor

# --- Runtime stage ---
FROM alpine:3.24

ARG ALPINE_MIRROR=https://dl-cdn.alpinelinux.org/alpine
RUN sed -i "s|https://dl-cdn.alpinelinux.org/alpine|${ALPINE_MIRROR}|" /etc/apk/repositories && \
    apk add --no-cache ca-certificates tzdata

WORKDIR /app

COPY --from=builder /src/server/bin/server .
COPY --from=builder /src/server/bin/multica .
COPY --from=builder /src/server/bin/migrate .
COPY --from=builder /src/server/bin/maintenance .
COPY --from=builder /src/server/bin/backfill_task_usage_hourly .
COPY --from=builder /src/server/bin/backfill_codex_usage_cache .
COPY --from=builder /src/server/bin/agent_secrets .
COPY --from=builder /src/server/bin/rekey_secrets .
COPY --from=builder /src/server/bin/reset_two_factor .
COPY server/migrations/ ./migrations/
COPY LICENSE NOTICE ./
# /app is the server root (/app/server is the server binary), so the ee
# LICENSE sits at ee/LICENSE, as it does under server/ in the repository.
COPY server/ee/LICENSE ./ee/LICENSE
COPY docker/entrypoint.sh .
RUN sed -i 's/\r$//' entrypoint.sh && chmod +x entrypoint.sh

EXPOSE 8080

ENTRYPOINT ["./entrypoint.sh"]
