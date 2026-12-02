# --- Build stage ---
FROM golang:1.27.4-alpine AS source

RUN apk add --no-cache git

WORKDIR /src

# Cache dependencies
COPY server/go.mod server/go.sum ./server/
RUN cd server && go mod download

# Copy server source
COPY server/ ./server/

# Build binaries
FROM source AS builder
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
RUN cd server && CGO_ENABLED=0 go build -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" -o bin/server ./cmd/server
RUN cd server && CGO_ENABLED=0 go build -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" -o bin/multica ./cmd/multica
RUN cd server && CGO_ENABLED=0 go build -ldflags "-s -w" -o bin/migrate ./cmd/migrate
RUN cd server && CGO_ENABLED=0 go build -ldflags "-s -w" -o bin/maintenance ./cmd/maintenance
RUN cd server && CGO_ENABLED=0 go build -ldflags "-s -w" -o bin/backfill_task_usage_hourly ./cmd/backfill_task_usage_hourly
RUN cd server && CGO_ENABLED=0 go build -ldflags "-s -w" -o bin/backfill_codex_usage_cache ./cmd/backfill_codex_usage_cache
RUN cd server && CGO_ENABLED=0 go build -ldflags "-s -w" -o bin/agent_secrets ./cmd/agent_secrets
RUN cd server && CGO_ENABLED=0 go build -ldflags "-s -w" -o bin/rekey_secrets ./cmd/rekey_secrets

FROM source AS host-cli-build
ARG CLI_OS
ARG CLI_ARCH
RUN cd server && CGO_ENABLED=0 GOOS="$CLI_OS" GOARCH="$CLI_ARCH" go build -o /out/multica ./cmd/multica

FROM scratch AS host-cli
COPY --from=host-cli-build /out/multica /multica

FROM source AS mac-services-build
COPY macos-local/references/ /src/server/internal/service/builtin_skills/multica-platform/references/
RUN cd server && CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -tags personal -trimpath -ldflags="-s -w" -o /out/api ./cmd/server && \
    CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate && \
    CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -tags personal -trimpath -ldflags="-s -w" -o /out/multica ./cmd/multica

FROM scratch AS mac-services
COPY --from=mac-services-build /out/ /

# --- Runtime stage ---
FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata

WORKDIR /app

COPY --from=builder /src/server/bin/server .
COPY --from=builder /src/server/bin/multica .
COPY --from=builder /src/server/bin/migrate .
COPY --from=builder /src/server/bin/maintenance .
COPY --from=builder /src/server/bin/backfill_task_usage_hourly .
COPY --from=builder /src/server/bin/backfill_codex_usage_cache .
COPY --from=builder /src/server/bin/agent_secrets .
COPY --from=builder /src/server/bin/rekey_secrets .
COPY server/migrations/ ./migrations/
COPY LICENSE NOTICE ./
COPY docker/entrypoint.sh .
RUN sed -i 's/\r$//' entrypoint.sh && chmod +x entrypoint.sh

EXPOSE 8080

ENTRYPOINT ["./entrypoint.sh"]
