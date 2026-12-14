# Multica Java backend

This is an incremental port of the open-source HTTP server to Java 21 and Spring Boot 3.3.13.
The default server, its background jobs, the CLI, the daemon and the migration command still run in Go.
Run the Java process on the same host, from the same checkout and with the same database, time zone and public configuration.
Keep its port private. The public configuration advertises capabilities of the combined deployment.

## Build and test

Use JDK 21, Maven, the Go version selected by `server/go.mod`, a disposable PostgreSQL database and an isolated Redis database.
Run these commands from the repository root with `DATABASE_URL` set to the test database.
The Java process reads the migration versions packaged from `server/migrations`. Only the existing Go command applies migrations.

```sh
(cd server && go run ./cmd/migrate up)
export MULTICA_TEST_DATABASE_URL="$DATABASE_URL"
export MULTICA_TEST_REDIS_URL=redis://127.0.0.1:6379/2
mvn -B -ntp -f server/java/pom.xml clean verify
```

Without the two `MULTICA_TEST_*` variables, Maven skips the corresponding integration suites.
The database tests use rollback transactions. The Redis test uses a unique counter and removes it.
The router comparison below creates fixtures in the test database. Never run it against a live deployment.

```sh
(
  set -eu
  export MULTICA_JAVA_SECRET="$(openssl rand -hex 32)"
  export MULTICA_TEST_JAVA_PORT=8081
  export MULTICA_JAVA_PREFERENCE_WRITES=true
  PORT="$MULTICA_TEST_JAVA_PORT" java -jar server/bin/java/multica-server.jar &
  pid=$!
  trap 'kill "$pid" 2>/dev/null || true' EXIT
  curl --retry 30 --retry-all-errors --retry-delay 1 -fsS "http://127.0.0.1:$MULTICA_TEST_JAVA_PORT/readyz"
  cd server
  go test -race -v -count=1 ./cmd/server -run '^TestJavaBackend'
)
```

## HTTP endpoints

`java -jar server/bin/java/multica-server.jar` listens on `127.0.0.1:${PORT:-8081}`.
Use a separate `PORT` for Go. The following routes can be exercised directly on the Java listener.
They receive no traffic from Go automatically.

| Method | Paths |
| --- | --- |
| GET | `/health`, `/readyz`, `/healthz`, `/api/config` |
| GET | `/api/share-links/{code}`, `/api/site/star` |
| POST | `/api/site/star/turns`, `/api/contact-sales`, `/auth/logout` |
| GET, OPTIONS | `/.well-known/oauth-protected-resource` and its subpaths, `/.well-known/oauth-authorization-server`, `/.well-known/openid-configuration` |
| GET | `/oauth/authorize` redirects to the configured web app |

`DATABASE_URL` accepts a PostgreSQL URI with a host. Use `REDIS_URL` for shared public rate limits.
The Redis client accepts `redis://` and `rediss://` with a database path or a `db` query parameter.
For a cluster set `REDIS_CLUSTER_MODE=true` and use database zero. Separate seed addresses with commas.
Unix sockets and other Redis query options are unsupported. Unset `REDIS_URL` for single-node operation.
Match `FRONTEND_ORIGIN`, `CORS_ALLOWED_ORIGINS`, `MULTICA_PUBLIC_URL`, `MULTICA_APP_URL`, the plugin origin,
cookie settings, trusted proxies and feature flags with the Go server.
Use JVM properties `-Dmultica.commit=...` and `-Dmultica.version=...` for build metadata.

## Delegating authenticated requests

Start both services with the same random 32-byte hex `MULTICA_JAVA_SECRET` from a secret store.
Set `MULTICA_JAVA_PORT` on the Go server to the Java listener port. Keep client traffic on Go.
Its existing middleware verifies credentials, token scope, workspace membership, guest restrictions and project access.
It sends a signed, time-limited request to the local `POST /internal/dispatch` endpoint.
Never expose this endpoint through a reverse proxy. Client cookies and authorization headers stay in Go.

| Method | Paths under `/api` |
| --- | --- |
| GET | `/workspaces`, `/workspaces/{id}`, `/workspaces/{id}/members`, `/workspaces/{id}/invitations`, `/workspaces/{id}/share-links` |
| GET | `/invitations`, `/invitations/{id}`, `/labels`, `/labels/{id}` |
| GET | `/projects`, `/projects/{id}`, `/projects/{id}/members`, `/projects/{id}/progress` |
| GET | `/issues/unread`, `/issues/subscribed`, `/issue-views`, `/issue-views/{id}` |
| GET | `/docs`, `/docs/{id}`, `/issue-statuses`, `/issue-workflows`, `/issue-workflows/{id}` |
| GET, PUT, PATCH | `/notification-preferences` |

Preference writes require `MULTICA_JAVA_PREFERENCE_WRITES=true` on **both** processes.
They use a unique signed nonce with an in-memory replay check on the local Java process.
An unavailable backend returns 502. After an uncertain write, read back the stored preferences before retrying.
Go can serve oversized reads, requests requiring a live document flush, and reads where project visibility changed.
Go also handles first-read catalog initialization and avatar signing.

To roll back, unset `MULTICA_JAVA_PORT` and restart Go before stopping Java.
Remove any direct Java routes from the proxy first. No schema rollback is needed.

## Remaining boundaries

The Java listener does not yet run the complete API, identity provider, live collaboration, WebSockets, object storage,
external integrations or background workers. Keep those on Go. Public storage settings are derived from configuration
and assume the Go storage service is initialized. The sales form stores an inquiry and publishes a local Spring event.
External analytics and metrics delivery remain in Go. Keep sales traffic on Go where those consumers are required.
