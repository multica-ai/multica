# Multica Java backend

This is an incremental port of the HTTP server to Java 21 and Spring Boot 3.3.13.
The default server, its background jobs, the CLI, the daemon and the migration command still run in Go.
Run the Java process on the same host, from the same checkout and with the same database, time zone and public configuration.
Use the same PostgreSQL session time zone for both processes. Daily agent activity follows the database session's day boundary.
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

For project folders, build the separate extension with `mvn -B -ntp -f server/java/pom.xml -Pee clean verify`.
The extension jar is `server/bin/java-ee/multica-server.jar` and includes the [extension license](../ee/LICENSE).
The default build in `server/bin/java` excludes this code and its queries.

Without the two `MULTICA_TEST_*` variables, Maven skips the corresponding integration suites.
Database tests use rollback transactions or committed, isolated fixtures with explicit cleanup for multi-connection tests.
Redis tests remove their own keys. SMTP, Resend and OAuth tests use local fixtures.
Reserve an additional disposable loopback Redis database for the router comparison. It leaves a bounded test stream.
The Go tests bind the mail port on loopback to capture the code in memory.
The router comparison below creates fixtures in the test database. Never run it against a live deployment.

```sh
(
  set -eu
  export JWT_SECRET="$(openssl rand -hex 32)"
  export MULTICA_JAVA_SECRET="$(openssl rand -hex 32)"
  export MULTICA_VERIFICATION_CODE_SECRET="$(openssl rand -hex 32)"
  export MULTICA_TEST_JAVA_PORT=8081
  export MULTICA_TEST_MAIL_PORT=8082
  export MULTICA_TEST_JAVA_RELAY_REDIS_URL=redis://127.0.0.1:6379/3
  export MULTICA_JAVA_PREFERENCE_WRITES=true
  REDIS_URL="$MULTICA_TEST_JAVA_RELAY_REDIS_URL" MULTICA_JAVA_REALTIME_RELAY=true REALTIME_RELAY_SHARDS=1 \
  SMTP_HOST="" RESEND_API_KEY=local-test RESEND_BASE_URL="http://127.0.0.1:$MULTICA_TEST_MAIL_PORT/" \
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

## Direct authentication and workspace APIs

To compare direct requests, configure the same `JWT_SECRET`, `AUTH_TOKEN_TTL`, `COOKIE_DOMAIN`,
`MULTICA_VERIFICATION_CODE_SECRET` and access and signup policies on both processes.
Without a signing key, the direct login and authenticated endpoints return 503.
For cookie writes echo a CSRF cookie in `X-CSRF-Token`. Bearer sessions and personal access tokens
can use the routes below. Supply `X-Workspace-ID` on workspace requests without a workspace ID in the path.
The delegated routes listed in the next section can also be called directly with these credentials.

| Area | Additional direct routes |
| --- | --- |
| Login | POST `/auth/send-code`, `/auth/verify-code`, `/auth/google`, `/api/auth/refresh`, `/api/cli-token` |
| Profile | GET and PATCH `/api/me`, onboarding, cloud waitlist, release notes and star prompt actions |
| Personal access tokens | GET and POST `/api/tokens`, POST `/api/tokens/current/renew`, DELETE `/api/tokens/{id}` |
| Inbox | List, count, summary, archive pages and facets, snoozed items, individual and bulk updates under `/api/inbox` |
| Preferences and pins | `/api/issue-view-preferences`, auto-archive prompt, `/api/pins`, `/api/chat/pinned-agents`, workspace pin |
| Organization | Label and issue view mutations, invitation decline and revocation, share link rotation and revocation |
| Projects | Search, owner overview of private projects, activity, subscriptions, project resources and optional project folders |
| Issues | List, query, search, detail, children, child progress, duplicates, attachment inventory and timeline |
| Issue updates | Metadata, labels, reactions, property values, subscribers, subscribe, unsubscribe, subtree opt-out, undo, read and unread |
| Properties | List, create, read, change and archive definitions under `/api/properties` |
| Comments | List, pinned comments, idempotency lookup and comment pin, resolution and reaction changes |
| Task history | Issue active tasks, run history, usage, per-task messages and context receipts |
| Agents | Activity, run counts, task snapshot and `/api/agents/{id}/tasks` |
| Issue statuses | Create, update, reorder and archive under `/api/issue-statuses` |
| Workflows | Create, update, delete, handoffs and brief under `/api/issue-workflows`, switch via POST `/api/projects/{id}/workflow` |
| Documents | Search, version history and detail, comments and task runs under `/api/docs` |
| Dashboard | Daily, agent and squad reports for usage, runtime and failures under `/api/dashboard` on self-hosted instances |

Verification messages use `SMTP_HOST` and the associated SMTP settings, or `RESEND_API_KEY`.
With no mail provider, code requests return 503 unless a six-digit `MULTICA_DEV_VERIFICATION_CODE` is explicitly set
in a local, development or test environment. Codes are never printed. A verification row must still be active.
Google login uses `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` and `GOOGLE_REDIRECT_URI`.

Signed CloudFront cookies require `COOKIE_DOMAIN`, `CLOUDFRONT_DOMAIN`, `CLOUDFRONT_KEY_PAIR_ID` and an RSA key.
Use a Secrets Manager name in `CLOUDFRONT_PRIVATE_KEY_SECRET` or a base64 PEM in `CLOUDFRONT_PRIVATE_KEY`.
A specified secret takes precedence. A key load failure disables signing.

Issue attachment metadata uses local storage when `S3_BUCKET` is empty. With the `stable_attachment_urls`
client capability, download links use `MULTICA_PUBLIC_URL` or a relative path if unset.
For signed CloudFront links, `ATTACHMENT_DOWNLOAD_URL_TTL` accepts a positive Go duration and defaults to 30 minutes.
A link that requires signing returns 503 if it cannot be signed safely. Keep upload, download and thumbnail routes on Go.

Direct task tokens (`mat_`) require an active database task and a handler marked with `@TaskPermission`.
The server validates workspace selectors and checks the participants' roles and project access.
Triggers can access their own preferences and pins. Inbox access also requires runtime ownership.
Task tokens cannot delete notifications. Unmarked routes refuse them. Keep daemon and MCP traffic on Go.

Keep production clients on Go during comparison. Direct document reads see stored snapshots.
Route agent reads and requests with `flush=true` through Go when collaboration is active.
WebSocket connections, daemon notifications and cloud seat release still depend on Go.
Direct inbox summaries for workspace-bound personal tokens are restricted to their bound workspace.
Dashboard reporting is disabled on the Java listener when `MULTICA_CLOUD_URL` is set.

## Private realtime updates

Events are local by default. To send selected updates to an existing Go WebSocket server, set
`MULTICA_JAVA_REALTIME_RELAY=true` and supply `REDIS_URL`. Both services must use the same Redis database,
`REALTIME_RELAY_MODE=sharded`, shard count (`REALTIME_RELAY_SHARDS`, default 8), stream length and retention settings.
The listener rejects an empty Redis URL or a different relay mode on startup. The comparison uses a single shard
so test markers on the same stream can verify recipient order.

- Pin changes and issue view preferences reach only the member's connections in the current workspace.
- Issue read state and inbox read, archive, snooze and delete actions reach the recipient's connections across workspaces.
- The Java publisher validates the actor, recipient and payload, then appends after commit.
  A failed append logs a warning. It does not repeat the write or reverse the database change.
- Go handles replay, connection membership checks and delivery. Other events, including subscriber changes,
  new inbox notifications, comment updates and project activity, still require the Go write path for live updates.

Unset `MULTICA_JAVA_REALTIME_RELAY` to stop publishing from Java.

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

Delegated preference writes require `MULTICA_JAVA_PREFERENCE_WRITES=true` on **both** processes.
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
