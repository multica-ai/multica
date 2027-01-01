# Self-Hosting — Advanced Configuration

This document covers advanced configuration for self-hosted Multica deployments. For the quick start guide, see [SELF_HOSTING.md](SELF_HOSTING.md).

## Configuration

All configuration is done via environment variables. Copy `.env.example` as a starting point.

### Required Variables

| Variable | Description | Example |
|----------|-------------|---------|
| `DATABASE_URL` | PostgreSQL connection string | `postgres://multica:multica@localhost:5432/multica?sslmode=disable` |
| `JWT_SECRET` | **Required — no safe default.** Secret key for signing JWT tokens. A production backend refuses to boot if this is empty or a known placeholder. Generate with `openssl rand -hex 32`. | `openssl rand -hex 32` |
| `FRONTEND_ORIGIN` | URL where the frontend is served (used for CORS) | `https://app.example.com` |

### Database Pool Tuning (Optional)

These have sensible defaults and only need to be set when tuning a large or constrained deployment. For each pool, precedence is: its environment variable → `pool_*` query parameters on that pool's URL → built-in default.

| Variable | Description | Default |
|----------|-------------|---------|
| `DATABASE_MAX_CONNS` | pgxpool max connections per pod. `pod_count × DATABASE_MAX_CONNS` should stay well below the Postgres `max_connections` ceiling. With a connection pooler (PgBouncer / RDS Proxy / Supavisor) in front, this can be raised significantly. | `25` |
| `DATABASE_MIN_CONNS` | pgxpool warm baseline connections per pod. Auto-clamped to `DATABASE_MAX_CONNS`. | `5` |
| `DATABASE_REPLICA_URL` | Optional PostgreSQL read-only replica connection string. New connections are validated as read-only. Eligible eventual-consistency read paths (issue lists/search/comments/blockers, inbox reads, agent/run history and presence, chat session lists, and selected background scans) route to the replica; consistency-sensitive reads and writes stay on primary. | - |
| `DATABASE_REPLICA_MAX_CONNS` | Maximum replica connections per pod. This budget is independent of `DATABASE_MAX_CONNS`. | `10` |
| `DATABASE_REPLICA_MIN_CONNS` | Warm replica connections per pod. | `0` |

Budget the sum of primary and replica pool limits across every API pod against the PostgreSQL cluster connection ceiling, plus one connection per pod when data key encryption (`MULTICA_DATA_KEY_KMS_KEY_ID`) is enabled. The replica pool defaults to a five-minute connection lifetime (overridable with the `pool_max_conn_lifetime` URL parameter) so read-only validation is refreshed after promotion. Replica configuration is non-critical: invalid configuration or runtime connection failure makes replica-routed reads fall back to primary, with a short passive circuit preventing every request from paying the connection timeout. Only read paths that explicitly opt into eventual-consistency routing use the replica; all other reads stay on primary. Replica reads have no application-enforced staleness bound; monitor replication lag in the database layer and keep consistency-sensitive reads on primary.

<a id="email-required-for-authentication"></a>

### Login Code Delivery and Email

Multica supports two email backends. `SMTP_HOST` takes priority when set; otherwise `RESEND_API_KEY` is used. With neither configured and the login webhook disabled, verification codes are printed to the server log — copy them from there to log in.

#### Optional HTTPS login-code webhook

For self-hosted deployments, set both variables below to deliver login codes to your own HTTPS receiver. The URL must be absolute, have a host, and contain no embedded credentials or fragment. The secret must be non-empty printable ASCII without whitespace. Protect the receiver with the shared `Authorization: Bearer <secret>` header and keep the secret out of URLs, logs, and frontend configuration.

```dotenv
VERIFICATION_WEBHOOK_URL=https://hooks.example.com/multica/login
VERIFICATION_WEBHOOK_SECRET=replace-with-a-private-shared-secret
```

The backend sends one `POST` with `Content-Type: application/json` and the payload below. Codes expire after 600 seconds. Any 2xx response succeeds; redirects are not followed. The request uses a five-second timeout and is cancelled with the original sign-in request. Delivery failures return an error with no retry, email fallback, or code printed to the log. Invitations and other mail still use the existing SMTP → Resend → log path. Leave both variables empty to retain default email login; partial or invalid configuration prevents startup. Restart the backend after changes.

```json
{"email":"person@example.com","code":"123456","purpose":"login","expires_in_seconds":600}
```

The self-host Compose file forwards both variables to the backend; the source-build override inherits that mapping. After editing `.env`, apply it with:

```bash
docker compose -f docker-compose.selfhost.yml up -d backend
```

The SMTP, Resend, and log instructions below apply to default email login when both webhook variables are empty, and to invitation and other mail in either mode.

#### Option A: Resend (recommended for cloud deployments)

| Variable | Description |
|----------|-------------|
| `RESEND_API_KEY` | Your Resend API key |
| `RESEND_FROM_EMAIL` | Sender email address (default: `noreply@multica.ai`) |

#### Option B: SMTP relay (for self-hosted / on-premise deployments)

Use this option when your deployment cannot reach the public internet or you already have an internal mail relay (e.g. Exchange, Postfix, SendGrid on-prem).

| Variable | Description | Default |
|----------|-------------|----------|
| `SMTP_HOST` | SMTP relay hostname (setting this activates SMTP mode) | - |
| `SMTP_PORT` | SMTP port | `25` |
| `SMTP_FROM_EMAIL` | Sender for both the SMTP envelope and the `From` header. Sending fails if both sender variables are empty. | `RESEND_FROM_EMAIL` (the self-hosted Compose file sets it to `noreply@multica.ai` by default) |
| `SMTP_USERNAME` | SMTP username (leave empty for unauthenticated relay) | - |
| `SMTP_PASSWORD` | SMTP password | - |
| `SMTP_TLS` | `implicit` (aliases `smtps`, `ssl`) starts TLS on connect. `starttls` upgrades if the relay advertises STARTTLS, even on port `465`. | `implicit` on port `465`, `starttls` otherwise |
| `SMTP_TLS_INSECURE` | Set `true` to skip TLS certificate verification (self-signed / private CA certs) | `false` |
| `SMTP_EHLO_NAME` | EHLO/HELO name announced to the relay. Set a real FQDN when a strict relay (e.g. Google Workspace) rejects the default greeting from a public IP | machine hostname |

For authenticated relays outside localhost, use TLS. If the relay advertises `LOGIN` but not `PLAIN`, Multica uses `LOGIN` directly. Otherwise it tries `PLAIN` first and reconnects with `LOGIN` only if the relay advertises it and rejects `PLAIN` as unsupported, not for an incorrect password.

> **Note:** If neither Resend nor SMTP is configured, generated verification codes are printed to backend logs — copy them from there to log in. A fixed local testing code (e.g. `888888`) is **opt-in only**: set `MULTICA_DEV_VERIFICATION_CODE=888888` in `.env` and explicitly set `APP_ENV` to one of `development`, `dev`, `local`, or `test`. Any other `APP_ENV` value (including empty, `production`, `prod`, or `staging`) is treated as production and ignores the shortcut. **Never enable a fixed code on a publicly reachable instance.**

### Google OAuth (Optional)

| Variable | Description |
|----------|-------------|
| `GOOGLE_CLIENT_ID` | Google OAuth client ID |
| `GOOGLE_CLIENT_SECRET` | Google OAuth client secret |
| `GOOGLE_REDIRECT_URI` | OAuth callback URL (e.g. `https://app.example.com/auth/callback`) |

Changes take effect after restarting the backend / compose stack. The web UI reads `GOOGLE_CLIENT_ID` from `/api/config` at runtime, so no web rebuild is needed.

### Signup Controls (Optional)

| Variable | Description |
|----------|-------------|
| `ALLOW_SIGNUP` | Set to `false` to restrict new accounts to allowlisted or invited users |
| `ALLOWED_EMAIL_DOMAINS` | Optional comma-separated allowlist of email domains |
| `ALLOWED_EMAILS` | Optional comma-separated allowlist of exact email addresses |
| `DISABLE_WORKSPACE_CREATION` | Set to `true` to make `POST /api/workspaces` return 403 for every caller — users can only join workspaces they were invited to |
| `WORKSPACE_CREATION_ALLOWED_EMAILS` | Optional comma-separated list of exact email addresses allowed to create workspaces. When set, everyone else gets 403 from `POST /api/workspaces`. Ignored when `DISABLE_WORKSPACE_CREATION=true` |
| `ACCESS_ALLOWED_EMAILS` | Optional comma-separated list of accounts allowed to sign in and call the API: exact addresses or `*@domain` wildcards. When set, everyone else gets 403 on every API call |

Changes take effect after restarting the backend / compose stack. The web UI reads `ALLOW_SIGNUP` and `DISABLE_WORKSPACE_CREATION` from `/api/config` at runtime, so no web rebuild is needed.

#### Locking down workspace creation

`ALLOW_SIGNUP=false` restricts new accounts to allowlisted or invited users, but it does **not** block an already-signed-in user from creating another workspace via `POST /api/workspaces`. On a self-hosted instance where every issue/repo/agent must be visible to the platform admin, set `DISABLE_WORKSPACE_CREATION=true` to close that gap. The recommended bootstrap sequence is:

1. Start the instance with `DISABLE_WORKSPACE_CREATION=false` (the default).
2. Sign in as the admin and create the shared workspace.
3. Set `DISABLE_WORKSPACE_CREATION=true` and restart the backend. Optionally set `ALLOW_SIGNUP=false` at the same time if you also want to restrict new account creation.
4. Going forward, additional users join via invitation only — the "Create workspace" affordance is hidden in the UI and any direct API call returns 403.

#### Letting only selected users create workspaces

If a few people (for example platform or team leads) need to keep creating workspaces while everyone else only joins by invitation, set `WORKSPACE_CREATION_ALLOWED_EMAILS` instead of toggling `DISABLE_WORKSPACE_CREATION` back and forth:

```dotenv
WORKSPACE_CREATION_ALLOWED_EMAILS=alice@example.com,bob@example.com
```

`POST /api/workspaces` is evaluated in this order:

1. `DISABLE_WORKSPACE_CREATION=true` → 403 for everyone, including listed users.
2. `WORKSPACE_CREATION_ALLOWED_EMAILS` empty → allowed for every signed-in user (default).
3. The caller's account email matches an entry (case-insensitive) → allowed.
4. Otherwise → 403.

Things to know:

- The list only controls who can create a workspace. It is not an instance-admin role: listed users get no visibility into, or management rights over, workspaces they are not a member of. Keeping new workspaces visible to the people who run the instance still depends on inviting them.
- The UI does not hide the "Create workspace" entry points for unlisted users. They see the server's error message when they try.
- This list is separate from `ALLOWED_EMAILS` / `ALLOWED_EMAIL_DOMAINS`, which only control who can sign up.

> Note: setting `ALLOW_SIGNUP=false` enables invite-only account creation. A new user with a live pending workspace invitation can create an account with the invited email; users without an allowlist match or a valid invitation remain blocked. Invitations also permit emails outside configured allowlists when `ALLOW_SIGNUP=true`. Revocation does not delete accounts already created using an invitation or prevent those accounts from signing in. Combine this with `DISABLE_WORKSPACE_CREATION=true` when invitees must join an existing workspace instead of creating their own.

#### Restricting the whole instance to selected accounts

To let only certain people use the instance at all, set `ACCESS_ALLOWED_EMAILS`. Each entry is either an exact address or `*@domain` for every address on that domain:

```dotenv
ACCESS_ALLOWED_EMAILS=*@example.com,contractor@partner.com
```

- Empty (the default) → no restriction.
- Otherwise, sign-in (verification code and Google) is refused for any other email, and every authenticated API request from any other account returns 403 with code `access_not_allowed`. This covers browser sessions, personal access tokens, daemon tokens, and agent task tokens. A browser that is already signed in is signed out and told the account is not allowed.
- Bound IM channel messages and Slack slash commands from excluded accounts are refused before creating chats, issues, or agent runs. Queued tasks originated by an excluded account are failed when a daemon picks them up, before they start.
- WebSocket connections are refused too: a handshake authenticated by the session cookie gets 403, and a client that authenticates in its first message gets an error message and the connection is closed.
- Unlike `ALLOWED_EMAILS` / `ALLOWED_EMAIL_DOMAINS`, it applies to existing accounts too, and an invitation does not bypass it. Removing someone from the list cuts off their API access after a restart. File-download cookies (CloudFront signed cookies, when configured) that were already issued stay valid until they expire.
- `*@example.com` does not match subdomains such as `dev.example.com`; list them separately. Internationalized domains must be written in their ASCII form (`xn--...`).
- A malformed entry (for example `example.com` without `*@`, or a domain containing a space) stops the backend from starting.

### File Storage (Optional)

Uploads and attachments are written to local disk by default. Set `S3_BUCKET` to
use S3-compatible object storage instead.

`MULTICA_MAX_PREVIEW_SIZE` limits the stored file size for text and HTML
previews (default `2MiB`, maximum `16MiB`) with either storage backend.
Word (`.docx`), Excel (`.xls`, `.xlsx`), and supported archives have a
`16MiB` preview limit. A value below `2MiB` lowers both limits to that
value. Restart the API to apply changes.

#### Moving existing local attachments to object storage

Setting `S3_BUCKET` selects the object-storage backend; it does not copy files
from the uploads volume. Before switching, back up the uploads volume and keep
the same Compose project and volume names during upgrades.

For attachment records with site-relative `/uploads/<key>` URLs, copy each file
relative to `LOCAL_UPLOAD_DIR` to the same `<key>` in the private bucket. For
example, `workspaces/<workspace-id>/<attachment-id>.png` must retain the entire
workspace path. The S3 reader strips only `/uploads/` from these records, so the
existing attachment IDs and Markdown download links can stay unchanged. Do not
flatten objects to their filenames. URLs written with an absolute
`LOCAL_UPLOAD_BASE_URL` need a separately verified mapping before migration.

Compare byte counts and SHA-256 hashes between source files and downloaded
objects; exclude `.meta.json` sidecars and `.tmp` staging files from the copy.
Keep the original volume and a separate backup until authenticated downloads,
workspace/private-project denial cases, and anonymous object-access denial pass.
Record which objects were copied or missing. A database backup alone does not
contain the uploaded file bytes. Keep the bucket private and use `proxy` or
`presign`; exposing `/uploads/` through a static file server bypasses attachment
authorization.

#### Local disk (default)

| Variable | Description |
|----------|-------------|
| `LOCAL_UPLOAD_DIR` | Directory attachments are written to (default: `./data/uploads`). The default is **relative to the backend's working directory** — `/app` in the bundled image, where the compose file mounts the `backend_uploads` volume. The compose file does not pass this variable, so its uploads always stay on that volume; to move them, change the volume mount in a compose override. When running the binary manually it resolves against whatever directory you launched from, so set an absolute path; otherwise uploads land somewhere new each time the launch directory changes, and existing `attachment` rows point at files the server no longer looks for |
| `LOCAL_UPLOAD_BASE_URL` | Optional absolute base for attachment URLs (e.g. `http://localhost:8080`). Leave empty to store `/uploads/...` paths that stay relative to the API origin |

Uploads support files up to **100 MiB**. The backend allows an additional
1 MiB for multipart boundaries and metadata, and returns HTTP 413 for oversized
files or requests. The web upload route streams the body to the backend, so
Next Proxy's body-buffer limit does not truncate uploads, including requests
without `Content-Length`. If you deploy your own reverse proxy or ingress,
allow request bodies of at least **101 MiB** there too. The upload limit is fixed;
no upload-size environment variable is supported.

#### S3 / CloudFront

| Variable | Description |
|----------|-------------|
| `S3_BUCKET` | Bucket name only (e.g. `my-bucket`). Do **not** include the `.s3.<region>.amazonaws.com` suffix — the server constructs the public URL from `S3_BUCKET` + `S3_REGION` |
| `S3_REGION` | AWS region (default: `us-west-2`). Must match the bucket's actual region — used for both SDK signing and public URLs |
| `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` | Static credentials. When both are unset, the AWS SDK default credential chain is used |
| `AWS_ENDPOINT_URL` | Custom S3-compatible endpoint (e.g. MinIO, R2, B2). Setting this defaults to path-style URLs for backward compatibility |
| `S3_USE_PATH_STYLE` | Optional S3 addressing mode. Leave empty for the default (`true` when `AWS_ENDPOINT_URL` is set, `false` for AWS S3). Set `false` for S3-compatible providers that require virtual-hosted-style URLs |
| `ATTACHMENT_DOWNLOAD_MODE` | Attachment download behavior: `auto` (default), `cloudfront`, `presign`, or `proxy`. Use `proxy` for private buckets behind Docker/VPC-only endpoints such as `http://rustfs:9000`. Avatars follow the same policy — see below |
| `ATTACHMENT_DOWNLOAD_URL_TTL` | TTL for CloudFront signed URLs and S3 presigned download URLs (default: `30m`) |
| `CLOUDFRONT_DOMAIN` | CloudFront distribution domain — when set, public URLs use this host instead of the S3 host |
| `CLOUDFRONT_KEY_PAIR_ID` | CloudFront key pair ID for signed URLs |
| `CLOUDFRONT_PRIVATE_KEY` | CloudFront private key (PEM format) |

#### Avatars on a private bucket

User / agent / squad / workspace avatars are stored as the raw storage object
URL. When the bucket is public — a public `CLOUDFRONT_DOMAIN`, or the default
local-disk backend — that URL is served to clients unchanged.

When the bucket is private and no public CDN domain is configured (S3 with
Block Public Access, R2, MinIO), the API instead serves avatars from
`/api/avatars/<signature>/<key>` and resolves each request through
`ATTACHMENT_DOWNLOAD_MODE` — a presigned redirect, a CloudFront-signed
redirect, or a proxied body. The signature in the path is what authorizes the
read: an auth-gated URL cannot be used as an `<img src>` from the Desktop app
or a split-origin frontend, because the session cookie is `SameSite=Strict`.

Only image objects resolve through this route, and only ones that are
*avatar-class*: a standalone upload not attached to an issue, comment, chat, or
task. Pointing an `avatar_url` at a file someone attached to an issue is
rejected when it is set and 404s if it was already stored, so a private image
cannot be turned into a public link by way of the avatar field.

No configuration is required, and avatars uploaded before this behavior
existed are fixed without a backfill.

### Cookies

| Variable | Description |
|----------|-------------|
| `COOKIE_DOMAIN` | Optional `Domain` attribute for session + CloudFront cookies. **Leave empty** for single-host deployments (localhost, LAN IP, or a single hostname). For browser requests to a separate API subdomain, use the narrowest shared parent (e.g. `.example.com`). **Do not use an IP literal** — RFC 6265 forbids IP addresses in the cookie `Domain` attribute and browsers will drop such `Set-Cookie` headers. |

The `Secure` flag on session cookies is derived automatically from the scheme of `FRONTEND_ORIGIN`: HTTPS origins get `Secure` cookies; plain-HTTP origins (LAN / private-network self-host) get non-secure cookies so the browser can actually store them.

Leave `COOKIE_DOMAIN` empty when the browser uses the app host for both the UI and API, even if daemons use a separate API host. When the browser calls a different API host directly, it needs a shared cookie domain to read the CSRF value and send the `X-CSRF-Token` header on writes. That domain also shares the `multica_auth` session cookie with every host under it. See [Reverse Proxy](#reverse-proxy) for the split-domain configuration and its trust requirements.

### Server

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `8080` | Backend port — the one to edit. It is the port the backend process listens on for a local/bare run, and the host port the Compose self-host stack publishes. In Compose the container always listens on `8080` internally, so changing this needs no rebuild. |
| `BACKEND_PORT` | Value of `PORT` | Optional alias that overrides `PORT` for the backend. `API_PORT` and `SERVER_PORT` are further aliases; the **alias order** is `BACKEND_PORT` → `API_PORT` → `SERVER_PORT` → `PORT` → `8080`, and it is the same in `Makefile`, `scripts/local-env.sh` and `docker-compose.selfhost.yml`. Leave them unset unless the host port must differ from the port the process listens on. |
| `METRICS_ADDR` | empty | Optional Prometheus metrics listener, for example `127.0.0.1:9090` |
| `FRONTEND_PORT` | `3000` | Frontend port. Host port in Compose; the container always listens on `3000` internally. |
| `CORS_ALLOWED_ORIGINS` | Value of `FRONTEND_ORIGIN` | Comma-separated list of allowed origins. Governs **both** the HTTP CORS allowlist **and** the WebSocket `Origin` check. A browser origin that isn't listed here (and isn't `localhost`) has its real-time WebSocket upgrade rejected with `403`, so live updates stop working until a manual refresh. |
| `ALLOW_PRIVATE_CLI_CALLBACK` | `false` | Set to `true` on self-hosted LAN deployments to allow strictly parsed RFC 1918 IPv4 addresses (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`) as browser CLI login callback hosts in addition to loopback (`localhost`, `127.0.0.1`, `[::1]`). Read by the web UI from `/api/config` at runtime (backend restart required, no web rebuild). |
| `WEB_PUSH_PRIVATE_KEY` | empty (off) | Optional raw base64url P-256 EC private key (API only) for Web Push browser notifications after the page closes; the server derives the public key. Keep the same key across API replicas of one deployment; see [Browser notifications](#browser-notifications). |
| `WEB_PUSH_CONTACT` | empty (off) | Monitored administrator email address (plain address without `mailto:`) paired with `WEB_PUSH_PRIVATE_KEY`. Both must be valid or browser push stays disabled; see [Browser notifications](#browser-notifications). |
| `LOG_LEVEL` | `info` | Log level: `debug`, `info`, `warn`, `error` |

> **Which source wins depends on the entry point**, and only the alias order above
> is shared. Docker Compose lets the calling environment outrank `.env`
> (`PORT=9100 docker compose … up -d` publishes 9100). `make` is the other way
> round: it `include`s the env file, so a value there outranks the same variable
> from your environment, and a `make selfhost PORT=…` command-line assignment
> outranks both. Editing the env file is therefore the one method that behaves
> the same everywhere. None of this affects whether the reported port is correct:
> `make selfhost` and both installers read the published port back from
> `docker compose port`, so the health check and the printed URL always match
> what Compose actually published.

The web development server is one intentional exception to the generic `PORT`
fallback: Next uses `PORT` for its own frontend listener before it evaluates the
rewrite configuration. Its backend fallback therefore accepts
`BACKEND_PORT` → `API_PORT` → `SERVER_PORT` → `8080`, while an explicit
`REMOTE_API_URL` or `NEXT_PUBLIC_API_URL` still takes priority.

### Feature Flags (Optional)

Some features are switched with `FF_<FLAG_KEY>` variables: `true`, `false` (or `on` / `off`), a percent rollout like `25%`, or a variant name.

| Variable | Default | Description |
|----------|---------|-------------|
| `FF_LOCAL_SEARCH_INDEX` | on | Web and Desktop keep a local search index per workspace. Set `off` to make clients search through the server again. |
| `FF_DASHBOARD_HISTORY_365D` | on | The 365-day range on the Analytics page. Set `off` if year-long dashboard queries are too slow for your database. |

With Docker Compose, set them in `.env` and run `make selfhost` (or `docker compose -f docker-compose.selfhost.yml up -d`) again. `docker-compose.selfhost.yml` passes only the flags listed above, and only when they are set, so leave a flag out of `.env` to keep its default: a flag set to an empty value is off.

With Helm, list flags by key under `backend.config.featureFlags`; each becomes `FF_<KEY>` in the backend ConfigMap, and the backend restarts when they change:

```yaml
backend:
  config:
    featureFlags:
      local_search_index: false
```

### Live Doc Co-editing (Optional)

Docs work without it: every edit saves through the API. The `collab` service adds live co-editing, where everyone in a doc sees each other's cursors and changes as they type. Docs over 65,536 characters still use the revision-checked API, up to the storage limit of 262,144 characters. Editors never connect to `collab` directly. They open a WebSocket to `/collab` on the backend, the same way they reach `/ws`, and the backend forwards it.

| Variable | Service | Description |
|----------|---------|-------------|
| `COLLAB_SECRET` | backend, collab | Shared secret that signs editor tickets and authenticates the backend and collab to each other. Generate with `openssl rand -hex 32`. In `docker-compose.selfhost.yml`, setting it is also what points the backend at the collab service. |
| `COMPOSE_PROFILES` | Compose | Add `collab` to start the collab service (`COMPOSE_PROFILES=collab`). |
| `COLLAB_INTERNAL_URL` | backend | Where the backend reaches collab. Compose derives `http://collab:8095` from `COLLAB_SECRET`; set it only when collab runs elsewhere. Live editing is off whenever this or `COLLAB_SECRET` is empty. |
| `COLLAB_CALLBACK_ADDR` | backend | Listen address of the backend's collab callbacks, where collab loads and stores docs (default `:8096`). It is separate from the public port so that no reverse proxy or published port reaches it: anyone who can call it with the secret reads and writes every workspace's docs. The public port answers these paths with 403. |
| `MULTICA_API_URL` | collab | Where collab reaches those callbacks. Compose sets `http://backend:8096`. |
| `COLLAB_MAX_SOCKETS_PER_CLIENT` | backend | Live editing WebSockets one client IP may hold open through `/collab` (default 100; one per tab). Uses `MULTICA_TRUSTED_PROXIES` to find the client IP behind a proxy. |
| `COLLAB_MAX_CONNECTIONS_PER_ACTOR`, `COLLAB_MAX_DOCUMENTS_PER_WORKSPACE` | collab | Live connections one person or agent may hold (default 100), and docs one workspace may keep open at once (default 500). Past either, new joins fall back to saving through the API. |
| `COLLAB_MAX_HEAP_RATIO` | collab | Share of the Node heap limit past which collab loads no further docs (default 0.8). Set the heap limit below the container's memory limit with `NODE_OPTIONS=--max-old-space-size=<MB>`. |
| `COLLAB_MAX_MESSAGE_BYTES` | collab | Largest WebSocket message accepted, before authentication too (default 8 MiB). |
| `MULTICA_CDN_DOMAIN` | collab | Must equal the CDN domain the backend reports, so links to uploaded files become the same nodes the editor makes. That is `CLOUDFRONT_DOMAIN` with S3 storage, and the host of `LOCAL_UPLOAD_BASE_URL` with local uploads (empty when that is unset). Compose fills it from `CLOUDFRONT_DOMAIN`. |
| `MULTICA_COLLAB_IMAGE` | Compose | Image repository; the tag follows `MULTICA_IMAGE_TAG`. |

Turn it on with both lines in `.env`, then `make selfhost` (or `docker compose -f docker-compose.selfhost.yml up -d`):

```bash
COLLAB_SECRET=<openssl rand -hex 32>
COMPOSE_PROFILES=collab
```

Set them together. A secret with no running collab service leaves every editor waiting 8 seconds before it falls back to saving through the API. Run exactly one collab instance: each open doc lives in that one process's memory. Use a secret of its own for every deployment, and rotate it (restarting backend and collab together) whenever it may have leaked. Keep the collab service and the backend's callback port (`COLLAB_CALLBACK_ADDR`) off any network other than the one they share; the Helm chart can enforce that with `collab.networkPolicy.enabled`. A reverse proxy needs a `/collab` route next to `/ws` (see [Reverse Proxy](#reverse-proxy)).

### Private CA Certificates (Optional)

The backend checks the TLS certificates of the HTTPS services it calls against
the system trust store in its image. A service whose certificate comes from an
internal CA — for example a [self-hosted Gitea, Forgejo, or GitLab](https://multica.ai/docs/vcs-integration)
— fails until the backend trusts that CA. Connecting such a Git provider reports
that its certificate is signed by a certificate authority the server does not
trust.

Add the CA to the backend's trust store rather than turning verification off.
The backend is a Go program: on Linux it loads the system certificate bundle
plus every PEM file in the directories listed in `SSL_CERT_DIR`. Mount the CA
into its own read-only directory and list it after the system directory:

```
SSL_CERT_DIR=/etc/ssl/certs:/etc/multica/ca-certs
```

**Kubernetes (Helm):** create a ConfigMap whose keys are PEM files, then point
`backend.extraCACerts.configMap` at it. The chart mounts it at
`/etc/multica/ca-certs` and sets `SSL_CERT_DIR` as above.

```bash
kubectl -n multica create configmap multica-extra-ca --from-file=internal-ca.crt
helm upgrade multica oci://ghcr.io/multica-ai/charts/multica \
  --version <chart-version> -n multica --reuse-values \
  --set backend.extraCACerts.configMap=multica-extra-ca
```

**Docker Compose:** put the PEM files in a directory next to
`docker-compose.selfhost.yml` (here `./ca-certs`) and add an override file,
`docker-compose.ca.yml`:

```yaml
services:
  backend:
    environment:
      SSL_CERT_DIR: /etc/ssl/certs:/etc/multica/ca-certs
    volumes:
      - ./ca-certs:/etc/multica/ca-certs:ro
```

```bash
docker compose -f docker-compose.selfhost.yml -f docker-compose.ca.yml up -d backend
```

Pass both files every time you run a command that recreates the backend. A
command with only `docker-compose.selfhost.yml`, such as `make selfhost`,
recreates the backend without the CA.

Things to know:

- **The backend reads the CA only when it starts.** After you add or replace a
  CA file, restart the backend: `kubectl -n multica rollout restart deploy/multica-backend`,
  or `docker compose -f docker-compose.selfhost.yml -f docker-compose.ca.yml restart backend`.
  With Compose, `up -d` is not enough here: the container's configuration has
  not changed, so Compose keeps the running container. With Helm, a
  `helm upgrade` also restarts the backend when the ConfigMap has changed.
- **The CA applies to the whole backend process**, not only the Git provider
  integration: every outbound TLS client in the backend that uses the system
  trust store trusts it too.
- **Daemons get the CA for git too.** Daemons clone and fetch workspace
  repositories with the `git` installed on their machine, which never sees the
  backend's `SSL_CERT_DIR`. The backend therefore sends the certificates from
  the directories you added to `SSL_CERT_DIR` (the system directories
  `/etc/ssl/certs` and `/etc/pki/tls/certs` are left out) to every daemon with
  the workspace repositories. The daemon adds them to the trust git already
  has on its machine and records the result in each workspace repository's
  git config, which its own clone and fetch and the git commands agents run in
  their checkouts all read. Nothing needs to be installed on the daemon's
  machine. Things to know about it:
  - The trust git already has is kept. If the daemon's machine sets a general
    `http.sslCAInfo` in its system or global git config, the certificates in
    that file are combined with the backend's; otherwise the system CA bundle
    is. The daemon writes the combination to a file of its own and does not
    change the system trust store or that git config.
  - Narrower settings on the daemon's machine win and are not combined: an
    `http.<url>.sslCAInfo` for a host, an `http.sslCAInfo` set in a
    repository's own config, and `GIT_SSL_CAINFO`.
  - Daemons pick up an added, replaced, or removed CA, and changes to the
    machine's own trust, the next time they refresh the workspace
    repositories, which happens before every checkout; they do not need a
    restart. The backend still does. Checkouts created while a CA was
    present keep working after it is removed.
  - Within those repositories, git trusts the backend's CAs for every host,
    not only the one that needs them.
  - Daemons on Windows do not apply it: Git for Windows verifies certificates
    against the Windows certificate store by default, so add the CA there.
- **Only the trust problem is fixed.** An expired certificate, or one that does
  not cover the host name in the URL, is still rejected; fix the certificate
  itself.

### Agent Secret Encryption

Agent environment variables, custom launch arguments and MCP server configs
often hold API keys. By default they are stored as plain JSON and the backend
logs a warning at startup. The codes of general invite links are stored in
plaintext by default too, and encrypted along with these settings.

To store them encrypted (AES-256-GCM), the backend needs AWS KMS: data keys
live in the `data_encryption_key` table wrapped by a KMS key, and the backend
unwraps them with `kms:Decrypt`. Set `MULTICA_DATA_KEY_KMS_KEY_ID` to the KMS
key ARN, add a data key to the table, then encrypt the settings that already
exist:

```bash
docker compose -f docker-compose.selfhost.yml exec backend ./agent_secrets encrypt
docker compose -f docker-compose.selfhost.yml exec backend ./agent_secrets status
```

`agent_secrets` prints counts only and is safe to rerun. Once the table holds a
key or any value is encrypted, the backend refuses to start without the KMS
configuration. To go back to a release older than this feature, run
`./agent_secrets decrypt` first. Adding keys, rotation and rollback are
described in [docs/agent-secret-encryption.md](docs/agent-secret-encryption.md).

### WeCom frame tracing

| Variable | Default | Description |
|----------|---------|-------------|
| `MULTICA_WECOM_TRACE` | empty (off) | `1` records every WeCom frame the backend reads and writes, including the first 120 runes of each message body. Anything else is off. |

Turn it on for a debugging session and unset it when the session ends. Before
you do:

- **It is read at boot, so changing it needs a backend restart** — `docker compose -f docker-compose.selfhost.yml up -d backend`. There is no runtime toggle. While it is on, the backend logs a warning on every startup saying so.
- **Anyone who can read the backend's logs can read the traced message text.** That is a wider audience than the WeCom chat it came from: your `docker logs` / journald / log shipper, and whoever administers them. The smart-bot secret is never read, and `token=` / `access_token=` / `code=` parameters are redacted out of message text — but user message content is not, and **an attachment's `Content-Disposition` and the filename read out of it are written verbatim**, up to 2048 runes and past the redactor. That line exists to show exactly how the storage backend encoded a name, and a redacted or truncated copy of it answers nothing; it also means an attachment's filename reaches your logs as sent.
- **Retention is your log stack's, not the application's.** The backend writes to stderr and keeps nothing itself, so how long the traced text survives is whatever your Docker logging driver or shipper is set to. If that is "forever", decide about it before enabling rather than after.

Each outbound frame produces two lines that share a `seq`: `dir=out` when it is
about to be written, and `dir=out.done` with `ok=true` / `ok=false` once the
socket has answered. `seq` is the frame's position in the write order, so the
pair tells you what this backend sent and in which order; an attempt with no
matching outcome is a write that never returned.

`ok=true` means the frame reached the socket, not that WeCom accepted it. For
the platform's verdict, match the frame's `req_id` against the `dir=in` line
answering it and read that line's `errcode` — a frame can be written
successfully and still be rejected there.

### CLI / Daemon

These are configured on each user's machine, not on the server:

| Variable | Default | Description |
|----------|---------|-------------|
| `MULTICA_SERVER_URL` | `ws://localhost:8080/ws` | WebSocket URL for daemon → server connection |
| `MULTICA_APP_URL` | `FRONTEND_ORIGIN`, then the profile’s `app_url` | Web address for browser sign-in. If none is set, run `multica setup self-host` first. Local setup defaults to `http://localhost:3000`. |
| `MULTICA_DAEMON_POLL_INTERVAL` | `30s` | Catch-up poll for tasks; WebSocket wake signals normally deliver work sooner |
| `MULTICA_DAEMON_WS_CLAIM_POLL_INTERVAL` | `3m` | Upper bound for healthy WebSocket claim safety polls, configured independently of `MULTICA_DAEMON_POLL_INTERVAL`; downward jitter keeps normal polls at `2m30s`–`2m45s`, while old servers and uncertain claims retain the ordinary poll interval |
| `MULTICA_DAEMON_HEARTBEAT_INTERVAL` | `15s` | Heartbeat frequency |

Browser login callbacks accept only loopback hosts (`localhost`, `127.0.0.1`,
`[::1]`) by default. For a browser on another LAN machine, enable
`ALLOW_PRIVATE_CLI_CALLBACK=true` on the backend (so the web app also accepts
strictly parsed RFC 1918 IPv4 literals) and run
`multica login --callback-host <CLI-machine-LAN-IPv4>`. With that setting on and
a private-IP app URL, `multica login` over SSH on the server machine uses the
server's LAN IPv4 without the flag. If route detection
selects an unsupported virtual-adapter address (for example `198.18.0.1`), login
stops before opening the browser. When the browser and CLI run on the same
machine, retry with `multica login --callback-host 127.0.0.1`; SSH-only machines
can use `multica login --remote` (open the printed URL on any device and paste
back the code it shows), token login (`multica login --token`), or the printed
SSH tunnel instructions. The login page reports invalid callback links instead of treating
them as ordinary web sign-ins.

Agent-specific overrides:

| Variable | Description |
|----------|-------------|
| `MULTICA_CLAUDE_PATH` | Custom path to the `claude` binary |
| `MULTICA_CLAUDE_MODEL` | Override the Claude model used |
| `MULTICA_CODEX_PATH` | Custom path to the `codex` binary |
| `MULTICA_CODEX_MODEL` | Override the Codex model used |
| `MULTICA_CODEX_INHERIT_USER_HOOKS` | Set `1` or `0` to override the daemon profile’s [Codex user hooks](https://multica.ai/docs/daemon-runtimes#codex-hooks) setting (off by default). Restart the daemon after changes. Enabling it lets runs started by other members on shared runtimes trigger your hooks. |
| `MULTICA_COPILOT_PATH` | Custom path to the `copilot` (GitHub Copilot CLI) binary |
| `MULTICA_COPILOT_MODEL` | Override the Copilot model used (note: GitHub Copilot routes models through your account entitlement, so this may not be honoured) |
| `MULTICA_OPENCODE_PATH` | Custom path to the `opencode` binary |
| `MULTICA_OPENCODE_MODEL` | Override the OpenCode model used |
| `MULTICA_CODEARTS_PATH` | Custom path to the `codearts` launcher or binary |
| `MULTICA_CODEARTS_MODEL` | Override the CodeArts model used |
| `MULTICA_OPENCLAW_PATH` | Custom path to the `openclaw` binary |
| `MULTICA_OPENCLAW_MODEL` | Select the registered OpenClaw agent ID used by default; the agent's `runtime_config.model_override` persistently overrides its underlying model for all newly claimed runs until changed or cleared |
| `MULTICA_OPENCLAW_CLI_TIMEOUT` | Deadline for each `openclaw config ...` call during task preparation (default 30s; accepts `45s` or `45`). Raise it when the local CLI is slow to start; the daemon also reads it from `backends.openclaw.cli_timeout` in the CLI config |
| `MULTICA_HERMES_PATH` | Custom path to the `hermes` binary |
| `MULTICA_HERMES_MODEL` | Override the Hermes model used |
| `MULTICA_PI_PATH` | Custom path to the `pi` binary |
| `MULTICA_PI_MODEL` | Override the Pi model used |
| `MULTICA_CURSOR_PATH` | Custom path to the `cursor-agent` binary |
| `MULTICA_CURSOR_MODEL` | Override the Cursor Agent model used |
| `MULTICA_GROK_PATH` | Custom path to the `grok` binary |
| `MULTICA_GROK_MODEL` | Override the Grok model used (e.g. `grok-4.5`) |

## Database Setup

Multica requires PostgreSQL 17. It does **not** use pgvector — no migration
declares a `vector` column or runs `CREATE EXTENSION vector`. The bundled image
is named `pgvector/pgvector:pg17` for historical reasons only; a stock
PostgreSQL 17 is sufficient.

Migrations reference four extensions:

| Extension | Migration | Required |
| --- | --- | --- |
| `pgcrypto` | `001_init` | **Yes** — a bare `CREATE EXTENSION`; the migration fails without it |
| `pg_trgm` | `137_search_index_pg_trgm_extension` | **Yes** — same, and the search indexes depend on it |
| `pg_bigm` | `032_issue_search_index` | No — wrapped in `DO ... EXCEPTION`, skipped with a `NOTICE` when unavailable |
| `pg_cron` | `076_task_usage_pgcron_extension` | No — same; the usage rollup runs in-process instead, see [Usage Dashboard Rollup](#usage-dashboard-rollup) |

`pgcrypto` and `pg_trgm` ship with every standard PostgreSQL 17 build
(`postgresql-contrib` on Debian/Ubuntu, bundled in Homebrew's `postgresql@17`
and in the official `postgres:17` image), so neither hard requirement needs a
custom image.

Search works without `pg_bigm`. Its bigram indexes help with short search terms,
including Chinese, Japanese, and Korean text. The bundled `pgvector/pgvector:pg17`
image uses `pg_trgm` fallbacks. For issue titles, project titles, and project
descriptions, the migration runner drops a fallback only when the corresponding
bigram index is usable. If you later remove that index, follow the
[rebuild instructions](server/cmd/migrate/README.md#title-search-trigram-fallback-retirement).

> Because `pg_bigm` and `pg_cron` are installed conditionally, a row in
> `schema_migrations` proves the migration ran, not that its objects exist. Run
> `SELECT extname FROM pg_extension` to see what a database actually has. To
> recover a missing comment-content search index, follow
> `server/cmd/migrate/README.md`.

### Using Docker Compose (Recommended)

The `docker-compose.selfhost.yml` includes PostgreSQL. No separate setup needed.

### Using Your Own PostgreSQL

If you prefer to use an existing PostgreSQL instance, confirm the migration role
can create the two required extensions:

```sql
CREATE EXTENSION IF NOT EXISTS "pgcrypto";
CREATE EXTENSION IF NOT EXISTS pg_trgm;
```

Set `DATABASE_URL` in your `.env` and remove the `postgres` service from the compose file.

### Running Migrations Manually

The Docker Compose setup runs migrations automatically. If you need to run them manually:

```bash
# Using the built binary
./server/bin/migrate up

# Or from source
cd server && go run ./cmd/migrate up
```

## Usage Dashboard Rollup

The Usage and Runtime dashboards read from `task_usage_hourly`, a derived table populated by `rollup_task_usage_hourly()`. As of MUL-2957 the backend runs this rollup **in-process** on every replica via a DB-backed scheduler (`sys_cron_executions`); a fresh self-host install needs no operator action — the bundled `pgvector/pgvector:pg17` image works without changes.

### How the in-process scheduler works

Every backend replica checks for work every 30 seconds. One replica claims each five-minute UTC plan in `sys_cron_executions`. The first call, `rollup_task_usage_hourly()`, advances the watermark by up to one day, stopping five minutes short of the present. It recomputes at most six distinct hourly buckets and queues the rest in `task_usage_hourly_dirty`.

For up to two minutes from the start of that call, the scheduler can start additional batches with `rollup_task_usage_hourly_drain()`. Each batch recomputes up to six hours in a separate transaction. Both functions take advisory lock `4246`. If another writer holds the lock, the first call returns zero and the drain returns `NULL`.

A `SUCCESS` row can still leave work for the next run. Compare the watermark across runs and check for queued rows older than it. The `drain_batches` count excludes the first call.

```sql
SELECT plan_time, status, attempt, runner_id,
       result->>'watermark_after' AS watermark_after,
       result->>'drain_batches' AS drain_batches,
       error_code, error_msg, started_at, finished_at
  FROM sys_cron_executions
 WHERE job_name = 'rollup_task_usage_hourly'
 ORDER BY plan_time DESC
 LIMIT 20;

SELECT s.watermark_at,
       EXISTS (SELECT 1 FROM task_usage_hourly_dirty d
               WHERE d.enqueued_at < s.watermark_at) AS pending_before_watermark
FROM task_usage_hourly_rollup_state s
WHERE s.id = 1;
```

### Compatibility — existing `pg_cron` registrations

If you previously registered the rollup as a `pg_cron` job (`SELECT cron.schedule('rollup_task_usage_hourly', '*/5 * * * *', …)`), it is safe to leave it in place: advisory lock 4246 prevents double-writes, and the loser path no-ops cleanly. To drop the redundant entry once the in-process scheduler is up:

```sql
SELECT cron.unschedule('rollup_task_usage_hourly')
  FROM cron.job WHERE jobname = 'rollup_task_usage_hourly';
```

An external cron job, systemd timer, or Kubernetes `CronJob` that calls `SELECT rollup_task_usage_hourly()` runs just the first batch. Keep the built-in scheduler running to process the remaining queue.

### Standalone backfill command

The scheduler revisits queued hours, including historical hours affected by a project move. If older usage predates the watermark and is missing from both the rollup and the queue, use `backfill_task_usage_hourly` to rebuild historical buckets.

```bash
# Docker Compose
docker compose -f docker-compose.selfhost.yml exec backend \
  ./backfill_task_usage_hourly --sleep-between-slices=2s

# Kubernetes
kubectl -n multica exec deploy/multica-backend -- \
  ./backfill_task_usage_hourly --sleep-between-slices=2s
```

The command walks `task_usage`'s full time range in monthly slices and calls the same idempotent primitive the in-process scheduler uses, so it's safe to re-run, to interrupt with Ctrl-C, and to run concurrently with the scheduler (advisory lock 4246 serialises them). Flags:

| Flag | Description |
|---|---|
| `--sleep-between-slices` | Pause between monthly slices to throttle read pressure on busy databases (e.g. `2s`). Recommended on production DBs with years of history. |
| `--months-back N` | Only backfill the last N months. **Requires `--force-partial`** because the watermark still advances past the skipped older buckets — those are permanently abandoned. |
| `--dry-run` | Log slices that would be processed without writing anything. |

After backfill completes, the rollup-state watermark is stamped to `now() - 5 minutes`, so the first scheduled tick after backfill does not redo history.

### `v0.3.4 → v0.3.5+` upgrade order

Migration `103` adds a fail-closed guard that refuses to drop the legacy daily rollups until `task_usage_hourly` has caught up. As of MUL-2957 the migrate command runs an idempotent monthly-slice backfill (under advisory lock 4246) **automatically** immediately before applying migration `103`, so v0.3.4 → v0.3.5+ upgrades complete in a single `migrate up` invocation — no operator step is required.

If you are upgrading from a binary that pre-dates MUL-2957 (or the auto-hook fails for an environmental reason), recovery is the manual path: run `backfill_task_usage_hourly` against the database, then re-run `migrate up` (or restart the backend container — migrations run automatically on startup). **Fresh installs are exempt** — the guard short-circuits when `task_usage` is empty, and the in-process scheduler picks up new buckets from the first tick.

## Manual Setup (Without Docker Compose)

If you prefer to build and run services manually:

**Prerequisites:** Go 1.26.9, Node.js 22, pnpm 10.28.2, PostgreSQL 17 — a stock install is enough, see [Database Setup](#database-setup).

```bash
# Start your PostgreSQL (or use: docker compose up -d postgres)

# Build the backend
make build

# Run database migrations
DATABASE_URL="your-database-url" ./server/bin/migrate up

# Start the backend server
DATABASE_URL="your-database-url" PORT=8080 JWT_SECRET="your-secret" ./server/bin/server
```

For the frontend:

```bash
pnpm install
pnpm build

# Start the frontend (production mode)
cd apps/web
REMOTE_API_URL=http://localhost:8080 pnpm start
```

## Reverse Proxy

In production, put a reverse proxy in front of both the backend and frontend to handle TLS and routing.

### Auth rate limiting behind a proxy

The backend limits sign-in requests by IP even when `REDIS_URL` is unset,
using an in-memory limiter. By default it uses the connecting peer's address,
so clients behind the same proxy share a limit.

If the browser signs in on the app domain, route `POST /auth/*` directly
from Caddy to the backend, even if daemons use a separate API domain.
Use the auth block in the single-domain example on the app host. This keeps
`GET /auth/callback` on the frontend. If the browser calls the API domain
directly, the API proxy already forwards those requests to the backend.

Set `MULTICA_TRUSTED_PROXIES` on the backend to a comma-separated list
of trusted proxy CIDRs so it can use `X-Forwarded-For`. At the public edge,
replace client-supplied forwarding headers with the verified client address.
If there are multiple proxies, verify each trusted hop in the chain.

Every trusted proxy must write plain IP addresses to `X-Forwarded-For`, without
a port. The backend reads the chain from right to left and stops at the first
entry that is blank or not an IP address, such as `203.0.113.50:4711` or
`unknown`. It then limits by the connecting proxy's address, so clients behind
that proxy share a limit.

For a container deployment, check the proxy's peer IP as seen by the backend.
Use a single `/32` for that IPv4 address (`/128` for IPv6). Avoid trusting
the entire Docker subnet, which could also include the frontend and other
containers. Recheck the address after recreating the proxy.

### Caddy (Recommended)

**Single-domain layout** — frontend and backend served on the same hostname (this is what `docker-compose.selfhost.yml` defaults to):

```
multica.example.com {
    # WebSocket route — must come before the catch-all
    @multica_ws path /ws /ws/* /collab /api/daemon/ws
    handle @multica_ws {
        reverse_proxy localhost:8080 {
            flush_interval -1
        }
    }

    # Send auth API requests directly to the backend for per-IP limits.
    @multica_auth {
        method POST
        path /auth/*
    }
    handle @multica_auth {
        reverse_proxy localhost:8080
    }

    # Everything else → frontend
    reverse_proxy localhost:3000
}
```

> Even on a single domain, set `FRONTEND_ORIGIN` / `CORS_ALLOWED_ORIGINS` to that public origin (e.g. `https://multica.example.com`) on the backend. The backend's default origin allowlist is `localhost` only, so without this it rejects the WebSocket upgrade from the public URL with `403` and real-time updates silently stop working. See [LAN / Non-localhost Access](#lan--non-localhost-access).

**Separate-domain layout** — frontend and backend on different hostnames:

```
app.example.com {
    reverse_proxy localhost:3000
}

api.example.com {
    @multica_ws path /ws /ws/* /collab /api/daemon/ws
    handle @multica_ws {
        reverse_proxy localhost:8080 {
            flush_interval -1
        }
    }

    reverse_proxy localhost:8080
}
```

Two non-obvious bits inside the `/ws` block are worth calling out — both are common reasons real-time updates "stop working" on a Caddy-fronted self-host. `/collab` is the WebSocket for [live doc co-editing](#live-doc-co-editing-optional) and needs the same treatment; it is harmless when collab is off:

- **`path /ws /ws/*` (not `/ws*`)** — bare `handle /ws` is an exact match, so future path variants under `/ws/` fall through to the frontend block. The obvious shortcut `handle /ws*` overcorrects in the other direction: Caddy's `*` is a glob without a path-segment boundary, so it would also catch unrelated paths like `/ws-foo`, which is a legitimate workspace URL (only the exact slug `ws` is reserved). Listing `/ws` and `/ws/*` explicitly covers both real cases without overreach.
- **`flush_interval -1`** — disables response buffering so WebSocket frames are forwarded as soon as they arrive. Without it, frames can sit behind Caddy's default flush window, which looks like delayed comments, missing typing indicators, or "comments only appear after a page refresh."

### Nginx

```nginx
# Frontend
server {
    listen 443 ssl;
    server_name app.example.com;

    ssl_certificate     /path/to/cert.pem;
    ssl_certificate_key /path/to/key.pem;

    location / {
        proxy_pass http://localhost:3000;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}

# Backend API
server {
    listen 443 ssl;
    server_name api.example.com;

    ssl_certificate     /path/to/cert.pem;
    ssl_certificate_key /path/to/key.pem;

    location / {
        proxy_pass http://localhost:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    # Daemon WebSocket
    location = /api/daemon/ws {
        proxy_pass http://localhost:8080;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_read_timeout 86400;
    }

    # Browser WebSocket
    location /ws {
        proxy_pass http://localhost:8080;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_read_timeout 86400;
    }

    # Live doc co-editing (same WebSocket settings)
    location /collab {
        proxy_pass http://localhost:8080;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_read_timeout 86400;
    }
}
```

When using separate domains for frontend and backend, set these environment variables accordingly:

```bash
# Backend
FRONTEND_ORIGIN=https://app.example.com
MULTICA_APP_URL=https://app.example.com
MULTICA_PUBLIC_URL=https://api.example.com
CORS_ALLOWED_ORIGINS=https://app.example.com
COOKIE_DOMAIN=.example.com           # narrowest parent covering both hosts — read the scope warning below

# Frontend (only if you are building the web image from source via docker-compose.selfhost.build.yml)
REMOTE_API_URL=https://api.example.com
NEXT_PUBLIC_API_URL=https://api.example.com
NEXT_PUBLIC_WS_URL=wss://api.example.com/ws
```

> **`NEXT_PUBLIC_API_URL` and `REMOTE_API_URL` take the backend's origin — scheme + host (+ port) — and no path.** Write `https://api.example.com`, never `https://api.example.com/api`. The browser client appends its own prefixes, so an `/api` suffix is doubled: requests go to `/api/api/...` instead of the backend's `/api/...` endpoints, breaking data calls and avatar loads. A trailing `/api` is now stripped defensively, but any other path is kept, because a reverse proxy may legitimately mount the whole backend under a prefix.
>
> This bites on upgrade: before v0.4.10 `NEXT_PUBLIC_API_URL` was inert in the published images, so a wrong value sat in `.env` doing nothing. v0.4.10 wired it through, and the stale value took effect. If you upgraded and the UI loads but nothing else does, check this variable first, then recreate the frontend container (`docker compose ... up -d --force-recreate frontend`) so the new value is picked up.

> **Set `COOKIE_DOMAIN` when the browser calls the API subdomain directly.** The web app uses an HttpOnly `multica_auth` cookie and reads `multica_csrf_session` (falling back to `multica_csrf`) to set the `X-CSRF-Token` header. Without a shared cookie domain, the page on `app.example.com` cannot read CSRF cookies issued by `api.example.com`. Reads can work while writes fail with `403 {"error":"CSRF validation failed"}`.
>
> After changing `COOKIE_DOMAIN`, delete the existing `multica_auth`, `multica_csrf_session`, and `multica_csrf` cookies on **both** hosts and log in again. Stale host-only cookies otherwise sit alongside the new domain-scoped ones and the browser sends both.

> **Scope `COOKIE_DOMAIN` as narrowly as possible.** The same value also scopes `multica_auth`, the session JWT, and the browser then sends it to **every** host under that domain. `HttpOnly` only stops page scripts from reading the cookie — it does not stop the server behind a sibling subdomain from receiving it on every request. Use the narrowest parent that still covers both hosts: for `agent.example.com` + `api.agent.example.com` that is `.agent.example.com`, **not** `.example.com`, which would also hand your users' session cookie to unrelated hosts such as a separately deployed `docs.example.com`.

Both of these must hold, or this layout is not safe to use:

- The frontend and backend share a common parent domain. Unrelated domains (`app.com` and `api.io`) cannot be covered by any `COOKIE_DOMAIN` value.
- Every host under that parent domain is operated by the same trusted party. If anything in scope is third-party hosted, or other teams can create records under it, a compromise or a rogue service there receives valid sessions for your deployment.

If either condition fails, use the same-origin layout below, which keeps the session cookie host-only.

### Same Origin (Recommended)

A separate API domain is not required. Leave `NEXT_PUBLIC_API_URL` and `NEXT_PUBLIC_WS_URL` at their defaults and the browser calls `/api` and `/ws` on the page's own origin, so no cross-host cookie problem can arise in the first place:

```bash
# Backend
FRONTEND_ORIGIN=https://app.example.com
MULTICA_APP_URL=https://app.example.com
MULTICA_PUBLIC_URL=https://app.example.com
CORS_ALLOWED_ORIGINS=https://app.example.com
COOKIE_DOMAIN=                       # empty: cookies are host-only on app.example.com, which is correct here

# Frontend
NEXT_PUBLIC_API_URL=                 # empty: the client uses relative /api paths on the page origin
NEXT_PUBLIC_WS_URL=                  # empty
REMOTE_API_URL=http://backend:8080   # upstream for /v1, /api, /auth, /health, and the MCP/OAuth paths listed below
```

Serve everything from the single `app.example.com` vhost. The frontend forwards `/v1`, `/api`, `/auth`, `/health`, `/mcp`, `/w/:slug/mcp`, `/.well-known/oauth-*`, `/.well-known/openid-configuration`, and `/oauth/{register,token,revoke}` to `REMOTE_API_URL` (while rendering `/oauth/authorize` in the web app).

Route WebSockets directly to the backend for browsers (`/ws`), live document editing (`/collab`) and daemons (`/api/daemon/ws`). If the daemon cannot establish its WebSocket connection, it falls back to polling. If you set `MULTICA_DAEMON_SERVER_URL`, it overrides `MULTICA_PUBLIC_URL` for daemon setup. Make sure the host it names also forwards `/api/daemon/ws`.

```nginx
# Add to the app.example.com server block above
location = /api/daemon/ws {
    proxy_pass http://localhost:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_read_timeout 86400;
}

location /ws {
    proxy_pass http://localhost:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_read_timeout 86400;
}

# Live doc co-editing (same WebSocket settings)
location /collab {
    proxy_pass http://localhost:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_read_timeout 86400;
}
```

See [WebSocket for LAN / Non-localhost Access](#websocket-for-lan--non-localhost-access) for why the rewrites cannot carry the `Upgrade` handshake.

This keeps cookies, CORS, and the WebSocket origin check on a single origin. It is both the configuration least likely to break and the safer one: the session cookie stays host-only, so no sibling subdomain can ever receive it. An `api.example.com` vhost can still be kept for CLI and daemon use: those clients authenticate with a `mul_` personal access token over `Authorization: Bearer`, which never goes through the cookie or CSRF path.

### Embedding Multica in Another Site

Browsers refuse to show Multica inside a page on another origin, because its pages send `X-Frame-Options: SAMEORIGIN`. An internal portal that embeds Multica in an `<iframe>` shows the browser's own "refused to connect" message instead. Opening Multica directly is not affected.

To allow a portal you trust, add a `Content-Security-Policy` with `frame-ancestors` in the proxy in front of the frontend. Browsers follow `frame-ancestors` and ignore `X-Frame-Options` when both are present.

```
# Caddy: replace the reverse_proxy line for the frontend
reverse_proxy localhost:3000 {
    header_down +Content-Security-Policy "frame-ancestors 'self' https://portal.example.com"
}
```

```nginx
# Nginx: add to the frontend's "location /" block
add_header Content-Security-Policy "frame-ancestors 'self' https://portal.example.com" always;
```

- **Add the header, do not replace it.** API responses that pass through the frontend carry their own `Content-Security-Policy`. In Caddy, the leading `+` keeps it.
- **List only sites you trust.** A site that can embed Multica can trick a signed-in user into clicking something in it.
- **The portal must share a parent domain and scheme with Multica**, such as `https://portal.example.com` and `https://multica.example.com`. The session cookie is `SameSite=Strict`, so on an unrelated domain the embedded page is always signed out.

## LAN / Non-localhost Access

By default, Multica works on `localhost`. If you access it from another machine on the LAN (e.g. `http://192.168.1.100:3000`), you need to tell the backend to accept that origin:

```bash
# .env — replace with your server's LAN IP
FRONTEND_ORIGIN=http://192.168.1.100:3000
CORS_ALLOWED_ORIGINS=http://192.168.1.100:3000
```

Then restart the stack:

```bash
docker compose -f docker-compose.selfhost.yml up -d
```

### WebSocket for LAN / Non-localhost Access

HTTP requests (issues, comments, file uploads) work on LAN out of the box — the frontend forwards `/api`, `/auth`, and `/health` to the backend. **WebSockets do not**: Next.js rewrites only forward HTTP requests, not the `Upgrade` handshake a WebSocket needs. If you open the app on `http://<lan-ip>:3000`, real-time features (chat streaming, live issue updates, notifications) will fail to connect until you do one of the following:

1. **Put a reverse proxy in front of the stack (recommended).** Nginx or Caddy terminates the WebSocket upgrade and forwards it to the backend on port 8080. See the [Reverse Proxy](#reverse-proxy) section above — the Nginx example already includes a `location /ws { ... }` block with the correct `Upgrade` / `Connection` headers. Once a proxy is in place the browser connects directly through it, so no frontend rebuild is needed.

2. **Bake a WebSocket URL into the web image.** If you are not running a reverse proxy, rebuild the web image with `NEXT_PUBLIC_WS_URL` pointing straight at the backend (port 8080 must be reachable from the browser):

   ```bash
   # In .env
   NEXT_PUBLIC_WS_URL=ws://<lan-ip>:8080/ws

   # Rebuild the web image so the build-time value is baked in
   docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml up -d --build
   ```

   `NEXT_PUBLIC_WS_URL` is a build-time variable (see `Dockerfile.web`), so setting it only in `environment:` on the pre-built image has no effect — you must use the `selfhost.build.yml` override that rebuilds the image.

**Also required: allowlist the browser origin.** The two options above fix the WebSocket *upgrade proxying*, but a second, independent setting gates the connection: the backend validates the WebSocket `Origin` header against an allowlist that defaults to `localhost` only. When you open Multica from any other origin — a LAN IP **or a public domain behind a reverse proxy** — set `CORS_ALLOWED_ORIGINS` (or `FRONTEND_ORIGIN`) on the backend to that exact origin and restart, exactly as shown under [LAN / Non-localhost Access](#lan--non-localhost-access) above. Otherwise the upgrade is refused with `403`: the backend logs `websocket: request origin not allowed by Upgrader.CheckOrigin` and the browser console loops `disconnected, reconnecting in 3s`, while HTTP requests (and manual page refreshes) keep working because they are same-origin to the page. The single value covers both HTTP CORS and the WebSocket origin check.

> **Note:** If you need to hard-code a different public API / WebSocket endpoint into the web image for any other reason, use the same source-build override: `docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml up -d --build`.

## Health Check

The backend exposes public health endpoints:

```text
GET /health
→ {"status":"ok","pid":1234,"commit":"unknown","started_at":"2026-01-01T00:00:00Z"}

GET /readyz
→ {"status":"ok","checks":{"db":"ok","migrations":"ok"}}

GET /healthz
→ same response as /readyz
```

Use `/health` for liveness. The process ID, build commit and start time in the
example identify the responding process. Use `/readyz` (or its alias `/healthz`)
for readiness. On HTTP 503, a failed database check reports `db` as `error`
and `migrations` as `unknown`. A missing migration reports `migrations` as
`out_of_date`. The server caches readiness results for three seconds.

## Prometheus Metrics

The backend can expose Prometheus metrics on a separate management listener:

```bash
METRICS_ADDR=127.0.0.1:9090 ./server/bin/server
curl http://127.0.0.1:9090/metrics
```

`METRICS_ADDR` is empty by default, so no metrics listener is started. The
public API port does not serve `/metrics`; keep it that way for internet-facing
deployments. HTTP request metrics start accumulating only after the metrics
listener is enabled. Metrics can reveal internal routes, traffic volume,
dependency state, and runtime health.

For Docker or Kubernetes deployments, prefer a private scrape path: bind the
metrics listener to an internal interface and protect it with private
networking, allowlists, NetworkPolicy, or proxy authentication. If you bind
`METRICS_ADDR=0.0.0.0:9090` inside a container, only publish that port to a
trusted network, for example a host-local mapping such as
`127.0.0.1:9090:9090`.

## Go Runtime Profiling

The backend exposes all standard Go pprof routes on the fixed loopback-only
management listener `127.0.0.1:6060`, including CPU, heap, allocs, goroutine,
block, mutex, threadcreate, symbol, and trace profiles:

```bash
go tool pprof 'http://127.0.0.1:6060/debug/pprof/profile?seconds=30'
go tool pprof http://127.0.0.1:6060/debug/pprof/heap
```

The public API port does not serve `/debug/pprof/`. The listener address is not
configurable and is never bound to a container or host network interface.
Profiles can reveal process internals and some captures add CPU or memory
pressure, so access should remain limited to operators on the same host or in
the same container network namespace.

A loopback listener inside a container belongs to that container's network
namespace and is not reachable directly from the host. With the Compose stack,
capture the profile inside the backend container and copy it out:

```bash
docker compose -f docker-compose.selfhost.yml exec backend \
  wget -qO /tmp/heap.pprof http://127.0.0.1:6060/debug/pprof/heap
docker compose -f docker-compose.selfhost.yml cp backend:/tmp/heap.pprof ./heap.pprof
go tool pprof ./heap.pprof
```

## Upgrading

```bash
docker compose -f docker-compose.selfhost.yml pull
docker compose -f docker-compose.selfhost.yml up -d
```

Pin `MULTICA_IMAGE_TAG` in `.env` to an exact release like `v0.2.4` if you want to stay on a specific version. Migrations run automatically on backend startup. They are idempotent — running them multiple times has no effect.
If the selected GHCR tag has not been published yet, fall back to `docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml up -d --build`.

## Browser notifications

Online alerts use the existing realtime connection. To also deliver notifications after the page closes, serve the web app over HTTPS and configure Web Push on the API. Keep the same private key on every API replica of a deployment, and generate a different key for each independent deployment. No Multica relay or additional worker service is needed.

1. Generate a private key once on a trusted machine. Save its output as a secret.

   ```sh
   node -e 'console.log(require("node:crypto").generateKeyPairSync("ec",{namedCurve:"prime256v1"}).privateKey.export({format:"jwk"}).d)'
   ```

2. Set `WEB_PUSH_PRIVATE_KEY` to that base64url value and `WEB_PUSH_CONTACT` to a monitored administrator email address (without a mailto prefix). The server derives the public key. With Compose, set both in the deployment environment and recreate the API container. Never expose the private key to the frontend or commit it.
3. Allow outbound HTTPS on port 443 to `fcm.googleapis.com`, `updates.push.services.mozilla.com`, `web.push.apple.com` and `*.notify.windows.com` (Windows Push Notification Services for Edge). Preserve the public origin and serve `/notifications.js` as JavaScript without a login redirect. In split-host setups the browser and API need working session cookies and CSRF configuration. Use separate web origins for separate installations.
4. Sign in on the site and enable push under **Settings → Notifications**. On iOS or iPadOS 16.4+, first install to the Home Screen and launch from there. Close the page and trigger a mention from a different account. Check that the alert opens the right site and workspace.

If only online alerts are available, check HTTPS, both server settings, the browser's notification permission and the service worker registration. Sign out and back in to replace a legacy token session. Unsupported push providers cannot register. After key rotation, reopen the site and enable push again. A normal HTTP LAN address does not support Web Push. Push delivery is best effort. Browser and OS settings, network restrictions, provider availability and server restarts can delay or drop alerts. The inbox remains available independently.
