# Acceptance Assistant (demo-showcase)

One plugin that exercises every shipped extension point at once, wearing a
coherent costume: an **acceptance assistant** for the multica issue flow. Every
issue gets an acceptance card; the workspace gets an acceptance console with a
host-managed checklist; a configured template drives a signed summary hook; and
every comment feeds a shared discussion counter. It exists because the other
examples each demonstrate one thing — this one installs the whole mechanism
surface in a single artifact, so a walkthrough of its lifecycle is a walkthrough
of the plugin system.

Like every example here, it carries no real business function. It is a demo and
a verification tool. `SPEC.md` in this directory is the requirement spec this
implementation was built against.

## What it contributes

| Contribution | Kind | What it demonstrates |
| --- | --- | --- |
| `panel` | `issue_panel` surface | The acceptance card: context, issue, comments, per-member note — all through the Action API, in a sandboxed iframe with no credential. |
| `console` | `page` surface | A workspace-level view; the extension point with no issue in context. |
| `generate_summary` | hook, `manual` + `ui`, `http` transport | A signed host-to-plugin round trip that writes back with the per-invocation callback token. |
| `comment_watch` | hook, `event` (`comment.created`) | Asynchronous delivery that never blocks the host, with a failure switch that makes retry and circuit-breaker behaviour observable. |
| `summary_template` | config, string (multiline) | The host-rendered config form; travels to hooks; never rendered from a secret. |
| `notify_key` | config, secret | Write-only: never echoed back, never in an iframe, never in a hook body, pruned when an upgrade drops it. |
| `checklist_item` | entity | A host-managed table created at install, dropped at uninstall, with full CRUD from the page. |
| storage, both scopes | `storage:user` / `storage:workspace` | Per-member notes and preferences vs. shared per-issue counters. |

## Scenario → component → mechanism

The demo's scenario letters, what each one looks like in the product, where it
lives in this directory, and which mechanism capability it verifies:

| # | Scenario | Component / file | Mechanism verified |
| --- | --- | --- | --- |
| a | Issue detail **acceptance card** (reads context + issue, shows the discussion count, keeps a private note) and the **Acceptance Console** page | `ui/dist/panel.js` (source `ui/src/panel.js`), `ui/dist/page.js` (source `ui/src/page.js`), manifest `contributes.surfaces` | Surface closed loop: bridge handshake, Action API calls (`/context`, `/issues/{id}`, `/issues/{id}/comments`, `/storage/*`, `/data/*`), `via_plugin_id` attribution on every write |
| b | Configure the **summary template** (multiline string) and the **notify key** (secret) | manifest `config`; form rendered by the host; hook body only carries the template | Host-rendered config form; secret stored write-only, absent from surfaces and from every hook request |
| c | Click **Generate the acceptance summary** → the plugin's server verifies the HMAC signature and posts a template-filled comment via the callback token | `ui/src/panel.js` (button), `server/handler.mjs` (`generate_summary` case), manifest `hooks[generate_summary]` | `X-Multica-Signature` HMAC verification, callback token valid only during the invocation, invocation recorded in the workspace's settings view |
| d | Every new comment fires the **discussion counter**; the failure switch makes retry/backoff/circuit-breaker watchable | `server/handler.mjs` (`comment_watch` case, `DEMO_FAIL_FIRST` / `DEMO_FAIL_ALWAYS`), host-side delivery machinery | `comment.created` asynchronous delivery that never blocks the host; bounded retries, backoff, circuit breaker |
| e | `storage:user` holds the panel note and preferences; `storage:workspace` holds the per-issue counters | `ui/src/panel.js` (`note-{issueId}`, `prefs`), `ui/src/page.js` (`discussion-{issueId}` list), `server/handler.mjs` (counter writes) | Two isolated scopes, quotas (1000 keys / 100 KB per key / 5 MB), uninstall cleanup |
| f | **Lifecycle drill**: disable → everything 403; upgrade that renames the template field → unreachable config pruned; uninstall → nothing left | `server/internal/handler/plugin_demo_showcase_example_test.go` drives the whole walk on the real manifest | Disable semantics (surface/Action API/hook/callback all refuse), config + secret prune on upgrade, full cleanup and entity-table drop on uninstall |
| g | On the console, **full CRUD on the checklist entity** (name / required / applies-to) | `ui/src/page.js` (create form doubles as the edit form: POST / PATCH / DELETE on `/data/checklist_item`), manifest `contributes.entities` | Entity field contract, host-owned columns untouched by PATCH, table created at install and dropped at uninstall, theme tokens follow the host |
| h | Publish twice: **zip upload** for the first release, then iterate from a local directory | Workspace settings page; `MULTICA_PLUGIN_DIR` | Both publish channels; local publishes get a `+dev.N` suffix; re-publishing an existing version is refused with 409 because published versions are immutable |

## Running it locally

### 1. Enable the mechanism

The plugin system ships behind flags that default to off; this demo never
changes a product default, so turn them on in your environment:

| Setting | What it does here |
| --- | --- |
| `plugins_v1` | Feature flag for the whole mechanism. |
| `MULTICA_PLUGIN_SECRET_KEY` | 32-byte key the host uses to encrypt plugin secrets (the `notify_key` field) and to sign surface tokens. Surfaces stay unavailable without it. |
| `MULTICA_PLUGIN_SURFACE_ORIGIN` | Dedicated origin that serves plugin surface frames, isolated from the app's own cookies. Required for any surface to load. |
| `MULTICA_PLUGIN_DIR` | Directory of locally-published plugins (publishing channel two below). |
| `MULTICA_PLUGIN_API_URL` | Public base of the Action API; hook callbacks (`callback_url`) point here. Optional on self-hosted setups, which serve the same `/v1` contract on the public URL. |

### 2. Generate a certificate that matches the manifest's net scope

The manifest's transport URLs are `https://127.0.0.1.sslip.io:8443/...`.
`127.0.0.1.sslip.io` is a public DNS name that resolves to loopback, used
because a hook endpoint must be an `https://` URL, the manifest's `net:` scope
must name the exact host, and scope domains must contain a dot — plain
`localhost` cannot be declared. Make a certificate for it once:

```bash
openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
  -keyout dev-key.pem -out dev-cert.pem \
  -subj "/CN=127.0.0.1.sslip.io" -addext "subjectAltName=DNS:127.0.0.1.sslip.io"
```

### 3. Run the hook server

Multica never runs it — the plugin author does. Node built-ins only:

```bash
MULTICA_SIGNING_SECRET=whsec_... node server/handler.mjs
```

The signing secret is the `whsec_…` shown once when you issue the plugin's
token in workspace settings. The server reads `TLS_CERT` / `TLS_KEY`
(defaulting to `dev-cert.pem` / `dev-key.pem` in the working directory) and
answers `GET /deliveries` with its own bounded delivery log — the host ALSO
records every call in its invocation log; both views exist on purpose.

Then name the dev exemptions, which let Multica dial a loopback address with a
self-signed certificate:

```bash
export MULTICA_PLUGIN_DIR=examples/plugins
export MULTICA_PLUGIN_DEV_ORIGINS=https://127.0.0.1.sslip.io:8443
export MULTICA_PLUGIN_DEV_CA=/path/to/your-dev-ca.pem
```

The dev switches change *which* certificate is trusted and *whether the address
must be public*. They never disable verification, and they never widen the
`net:` scope — the hook still cannot reach a host the administrator did not
approve.

### 4. Publish, install, and walk the flow

**Channel one — zip upload (first release).** Zip this directory, upload it in
workspace settings → plugins, and version `0.1.0` is stored as an immutable
published version.

**Channel two — local directory (iteration).** With `MULTICA_PLUGIN_DIR` set,
publish `demo-showcase` from the settings page; the host reads the directory and
lands it under a `+dev.N` build suffix (`0.1.0+dev.1`, `0.1.0+dev.2`, …), so a
fast edit-run loop never collides with the immutable release. Re-publishing a
version that already exists is refused with **409 — published versions are
immutable**; change the version instead.

Install the published version (the consent screen lists exactly the scopes the
manifest declares — grant them), fill in the config form (template text and the
notify key), and the walkthrough runs:

1. **Acceptance card** — open any issue; the panel reads the issue, counts its
   comments, and loads your private note (`storage:user`, keyed per issue).
2. **Generate the acceptance summary** — the host signs the call; the plugin's
   server verifies it, posts the template-filled summary with the callback
   token, and answers. Check the comment and the invocation log.
3. **Post a comment** — the `comment.created` event fires `comment_watch`,
   which increments `discussion-{issueId}` in `storage:workspace`. The card's
   counter line and the console's counters table both move.
4. **Acceptance Console** — the page lists and edits the checklist entity:
   add a check (POST), edit one in place (PATCH — only the fields you change
   travel; host-owned columns are never rewritten), delete one (DELETE).
5. **Observe retries** — restart the hook server with
   `DEMO_FAIL_FIRST=2`: the first two `comment_watch` deliveries answer 500 and
   arrive again with `attempt: 2, 3` before succeeding (the counter is written
   after the switch passes, so retries do not double-count). With
   `DEMO_FAIL_ALWAYS=1`, five failures inside five minutes trip the host's
   circuit breaker; deliveries pause without touching the host.
6. **Upgrade prune** — publish a `0.2.0` that renames or drops the template
   field; the unreachable stored config (and any secret whose field is gone)
   is pruned at upgrade.
7. **Disable** — the panel disappears and every Action API call, hook
   invocation, and callback answers 403, while all rows stay put for a
   re-enable.
8. **Uninstall** — one transaction takes the skill, both storage scopes,
   secrets, invocation records, the entity schema, its physical table, and the
   installation itself. Nothing is left to silently reattach on a reinstall.

## Tested

`server/internal/handler/plugin_demo_showcase_example_test.go` installs **this
manifest**, not a copy, and drives two walks:

- `TestDemoShowcaseHookRoundTripSignsCallsAndRevokesCallbacks` — the
  `generate_summary` round trip: the request reaches the plugin signed, the
  non-secret config reaches it while the secret does not, the callback comment
  lands during the invocation attributed to the triggering member with
  `via_plugin_id` set, and the token answers 401 the moment the invocation is
  over.
- `TestDemoShowcaseLifecyclePrunesOnUpgradeAndClearsOnUninstall` — full CRUD on
  the checklist entity through the Action API routes (including a PATCH that
  must not touch unpatched fields), then upgrade with the secret field dropped
  (its ciphertext row must be gone), disable (every door 403), and uninstall
  (every table empty, entity table physically dropped).

`server/pkg/plugincontract` also parses and installs every shipped example on
every commit, this manifest included.

The `.mjs` files are what you run by hand. The tests use Go servers that answer
the same contract, so CI does not need node.
