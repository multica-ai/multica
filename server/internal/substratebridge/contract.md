# M3 WebSocket Contract: Bridge ⇄ Shim

This is the frame contract the M2 bridge (`internal/substratebridge`) is
written against and the shim the M3 milestone must implement. One shim
process runs inside one substrate actor; it serves exactly one WebSocket
connection per run and terminates when the actor is suspended.

Orientation: "bridge" is the Multica-side ACP client; "shim" is the
actor-side process hosting the ACP agent backend. Everything is JSON.

## 1. Transport and identity handshake

- **Transport**: WebSocket, one text frame per JSON-RPC 2.0 message.
  Requests carry `id` (int64); replies carry `id` with either `result` or
  `error` (`{code, message, data?}`). Notifications carry no `id`.
- **TLS is mandatory on the control channel** (W3): the bridge validates
  `ServerURL`, `ATE URL` and `WSURLTemplate` at startup and refuses to run
  against a non-TLS endpoint unless the host is loopback (the documented
  local/test allowance). Every frame below — including the per-run token
  — is TLS-protected in production.
- **Dial**: the bridge dials `WSURLTemplate` (config) with `{actor}`
  substituted by the actor name, e.g. `wss://gateway/actors/mu-abc123/ws`.
  The upgrade request carries the **dial credential** in the
  `Authorization: Bearer <cred>` request header (`cred`, 32 bytes, hex):
  holding it is what authorizes this connection to open a session on that
  actor, and it is how the shim proves its own identity back to the
  bridge. The credential is **derived, not minted**:
  `cred = hex(HMAC-SHA256(key, "multica/substratebridge/dialcred/v1" + "\x1f" + epoch + "\x1f" + profileID + "\x1f" + revisionDigest))`,
  where `key` and `epoch` come from the per-profile bridge secret
  provisioned out of band (Vault; `SUBSTRATE_DIALCRED_KEY` and
  `SUBSTRATE_DIALCRED_EPOCH`). The derived value is provisioned
  out-of-band in the template env (`MULTICA_ACP_DIAL_CRED`) on the create
  path and is the verification expectation on every resolve: the bridge
  compares the stored revision's credential against its own derivation on
  every reuse and fails closed with `config_invalid` on mismatch — a
  stored revision is adopted only if its credential was derived from this
  bridge's secret for exactly this revision digest. The credential never
  travels in a URL or query string (the query-parameter carrier is
  removed — gateways/proxies must not need to redact URIs for the
  credential to stay secret) and never crosses an ACP frame. Rotating the
  secret (new key and a bumped epoch in one Vault write) changes the
  revision digest, so rotation re-issues revisions instead of invalidating
  them in place; previous-generation revisions become unreachable and
  drain. The shim rejects the upgrade with 401 (fail closed) when the
  header is missing, malformed, or does not match the provisioned
  credential, before any frame is exchanged; a matching credential still
  answers the hello challenge below. The shim must accept the connection
  immediately.
- **First frame, bridge → shim** (`multica/hello`, request):
  `{ "actor": <string>, "task_id": <string>, "nonce": <hex> }` — the
  actor name, run task id and a 16-byte random nonce.
- **Hello ack, shim → bridge** (reply to `multica/hello`):
  `{ "actor": <string>, "task_id": <string>, "mac": <hex> }` where
  `mac = hex(HMAC-SHA256(cred, nonce))` — the shim proves possession of
  the dial credential WITHOUT the credential itself crossing an ACP
  frame. The bridge verifies the MAC (and the echoed identity) BEFORE
  anything else is sent; a wrong or absent MAC closes the connection
  immediately and classifies as a protocol violation. The shim must not
  accept the handshake before the challenge is answered, and must never
  echo the dial credential or any `run_env` value in a frame.
- **Second frame, bridge → shim** (`multica/handshake`, request):
  the full per-run payload of §2 — sent only after the hello MAC
  verifies. The shim MUST treat this frame as the session's context: it
  seeds the process environment, triggers the checkout, and knows its
  Multica identity from it.
- **Handshake ack, shim → bridge** (reply to `multica/handshake`):
  `{ "actor": <string>, "task_id": <string> }` — the actor name and task
  id the shim believes it is running. The bridge verifies both against
  what it dialed; a mismatch closes the connection immediately
  (identity confusion = protocol violation).
- **Timing**: the bridge dials only after `ResumeActor` has returned —
  the substrate wakeup probe guarantees the shim's port is open. The
  dial may still race suspension; on `ws close` the bridge surfaces the
  failure through the normal failure path (availability/retryable if the
  plane said so).

## 2. Per-run payload (`multica/handshake` params)

| Field | Type | Carrier class | Notes |
|---|---|---|---|
| `task_id` | string | per-run | Multica task identifier |
| `issue_id` | string | per-run | owning issue (workspace-local) |
| `workspace_id` | string | per-run | Multica workspace UUID |
| `run_env` | map<string,string> | per-run | see below |
| `checkout` | `[{url, ref?}]` | per-run | repo checkout spec, empty = use workdir as-is |
| `remote_mcp` | object | per-run | optional remote MCP config; may contain secrets, never persisted |
| `prior_session` | string | per-run | prior ACP session id for continuity ("" = first run) |
| `custom_args` | string[] | per-run | agent's custom CLI arguments (W2: per-run carriage, never a template field); values over 32KiB rejected by the bridge before dialing |
| `config` | object | stable | the resolved stable config (same JSON the template carries) |
| `issue_key` | string | per-run | human issue key (e.g. `INFRA-1234`), omitted when unknown |
| `attempt` | int | per-run | daemon retry attempt counter (starts at 1) |

`run_env` keys mirror the local daemon namespace:

`MULTICA_TOKEN` (owner credential; secret — WS only), `MULTICA_TASK_ID`,
`MULTICA_ISSUE_ID`, `MULTICA_AGENT_ID`, `MULTICA_AGENT_NAME`,
`MULTICA_SERVER_URL`, `MULTICA_WORKSPACE_ID`.

The agent's custom env entries (per-run carriage, W5) are merged into
`run_env` after the bridge-owned keys above; names colliding with the
`MULTICA_*` namespace (case-insensitive) and oversize values are
rejected by the bridge before dialing, so the namespace stays bridge-owned.

The agent's custom CLI args (per-run carriage, W2) ride `custom_args` as a
JSON array — never shell-joined text — and are validated against the same
per-value cap as run env values. They are excluded from the stable config:
credential-shaped args must not persist in an immutable revision, and a
changed arg list must not force a new revision (rotation lands on the next
handshake, exactly like custom env).

The shim injects `run_env` into its child process env, replacing (not
merging) any same-named variables. Per-run secrets exist only inside the
handshake and the shim's process env: they must never be written to disk
unencrypted, logged, or included in a template revision.

`checkout`: the shim performs the clone/checkout itself (M3 choice),
inside `/data` (the durable per-issue volume). Bridge never ships git
credentials; the shim uses the daemon API with `MULTICA_TOKEN` for repo
fetch when needed.

## 3. ACP framing after the handshake

Once the ack is verified, both sides speak ACP (Agent Client Protocol,
JSON-RPC) over the same socket:

- `initialize` (bridge → shim, request): `{protocolVersion: 1,
  clientInfo: {name: "multica-substrate-bridge", version: "0.1.0"}}`.
  The shim MUST reply with `protocolVersion` equal to the version the
  bridge sent; a mismatch or an absent `protocolVersion` is a protocol
  violation (the bridge fails the run as
  `agent_error.protocol_violation`).
- `session/new` (bridge → shim): `{cwd: "/data", mcpServers: []}` →
  `{sessionId}`. `session/load` (bridge → shim):
  `{sessionId: prior_session, cwd: "/data", mcpServers: []}` →
  `{sessionId}`. A load rejection (session not found/unknown/expired —
  wording checked by the bridge) is not a run failure: the bridge falls
  back to `session/new` and records the continuity gap
  (`result.ResumeError`).
- `session/prompt` (bridge → shim):
  `{sessionId, prompt: [{type: "text", text: <run brief>}]}`. The reply
  carries `{sessionId?, stopReason}` (`end_turn` = success in M2).
  The bridge runs this under `RunTimeout` and a cancel-aware context.
- `session/update` (shim → bridge, notification): standard ACP update
  vocabulary, at minimum `agent_message_chunk`, `tool_call`,
  `tool_call_update`, `turn_end`. The bridge maps chunk/tool calls onto
  daemon run messages and accumulates text into the run output.
- `session/cancel` (bridge → shim, notification, id-less per ACP):
  best-effort propagation of a daemon cancellation. The shim must
  interrupt the model turn and reply to the pending `session/prompt` (or
  close the socket). There is no ack frame; the bridge treats the prompt
  context cancellation as the authoritative signal and posts the
  `cancel-ack` to the daemon itself. Ordering (W5): when the daemon
  cancels the run, the bridge sends this notification BEFORE closing the
  socket — the shim gets one notification's worth of lead time to stop
  the agent process; the close follows immediately and delivery is
  best-effort (a failure to deliver must not mask the cancellation).

### Shutdown

- The bridge always attempts `SuspendActor` (turn boundary, success or
  failure) before closing; the substrate plane stops the actor and the
  shim process dies with it. Socket close from either side outside an
  active run is unremarkable.
- Idle suspend (idle reaper) and GC hooks are documented in
  `internal/substratebridge/doc.go` for M5 wiring.

### Shim close codes

When the shim tears a run down it closes the socket with an app close
code from the 4000–4007 range (source of truth: the close-code const
block in `multica-substrate/shim/internal/shim/conn.go`):

| Code | Name | Meaning |
|---|---|---|
| 4000 | childExited | the agent process exited (clean or not) |
| 4002 | frameTooBig | a frame or child stdout line over the shim's caps (either direction) |
| 4003 | runExpired | handshake/run deadline watchdog fired |
| 4004 | superseded | a newer run connection replaced this one |
| 4005 | protocolErr | transport misuse (e.g. handshake before hello) |
| 4006 | runBusy | the single-run slot was not free in time |
| 4007 | handshakeFailed | checkout or workdir materialization failed; the shim replies with the error and closes, so the run slot is released for retry |

(4001 is unused.) New codes must be added here when introduced on the
shim side. The bridge deliberately treats these codes opaquely — any
socket close outside a successful run is wrapped as `errTransportClosed`
and classified through the normal failure path
(`internal/substratebridge/ws.go`) — so the table exists for operators
and for telling shim-initiated teardowns apart from transport bugs.

### Error vocabulary

Shim-initiated errors use JSON-RPC codes; the bridge classifies them:

| Condition | Class the bridge reports |
|---|---|
| context overflow (message text) | `agent_error.context_overflow` (not retryable) |
| provider rate limit / 429 | `agent_error.provider_rate_limit` (retryable) |
| session not found on load | resume fallback, no failure |
| other ACP error | `agent_error.provider_error` |
| socket death / no route | `runtime_offline` (retryable) or timeout per context |
