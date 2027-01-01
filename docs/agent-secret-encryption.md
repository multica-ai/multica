# Agent secret encryption at rest

Agent settings that routinely carry credentials are stored encrypted:

| Column | Sealed copy | Plaintext column once sealed |
|---|---|---|
| `agent.custom_env` | `agent.custom_env_sealed` | `'{}'` |
| `agent.custom_args` | `agent.custom_args_sealed` | `'[]'` |
| `agent.mcp_config` | `agent.mcp_config_sealed` | `NULL` |
| `squad_member.custom_env` | `squad_member.custom_env_sealed` | `'{}'` |
| `workspace_mcp_server.config` | `workspace_mcp_server.config_sealed` | `NULL` |
| `agent_task_queue.runtime_mcp_overlay` | in place, as a JSON string `"multica-sealed:v1:…"` | — |
| `workspace_share_link.code` | `workspace_share_link.code_sealed` | `NULL` |

A non-NULL sealed column is authoritative. The plaintext column keeps a
placeholder so a build without this feature never reads ciphertext as
configuration: it sees an agent with no env, no args and no MCP servers.

An invite code is found by its SHA-256 in `workspace_share_link.code_hash`; the
sealed copy only lets admins copy the link again. A database that was encrypted
before that column existed needs one more `./agent_secrets encrypt` once every
replica runs a build with migration 1069: until then existing codes stay in
plaintext. A build older than that cannot list or accept a sealed link.

## Format

AES-256-GCM through `internal/util/secretbox`. Each value is

```
0x01 | key id (4 bytes, big-endian) | nonce (12) | ciphertext | tag (16)
```

The additional data binds the format version, the key id, the column name and
the owning workspace id, so a value copied to another column or another
workspace's row fails to open, and its key id cannot be rewritten.

## Data keys

Data keys live in the shared `data_encryption_key` table (migration 760), one
row per key, each wrapped by AWS KMS. The table is not specific to agent
settings: other encrypted columns are meant to use the same keys, kept apart by
the column name in the additional data. **The API server never adds keys**; a
separate key service does. Loading, polling and the ciphertext format live in
`server/internal/datakey`, so another column only supplies its own context
(column name and owner id). The contract for that service:

- `id`: strictly greater than every existing id. The highest id seals new
  values.
- `wrapped_key`: the `CiphertextBlob` of `kms:GenerateDataKeyWithoutPlaintext`
  with `KeySpec=AES_256`, under the KMS key the servers are pinned to
  (`MULTICA_DATA_KEY_KMS_KEY_ID`), with the encryption context
  `multica:purpose=data-encryption-key` and `multica:key_id=<id>`.
- Rows are never updated or deleted: every value sealed with a key must stay
  readable. The table rejects `UPDATE`, `DELETE` and `TRUNCATE`.
- Before inserting a row, decrypt its `wrapped_key` once with the servers' IAM
  role, the pinned KMS key and exactly this encryption context. Insert only
  if that succeeds: a row is permanent, and one that the servers cannot unwrap
  is skipped and logged on every poll.

```bash
aws kms generate-data-key-without-plaintext \
  --key-id "$KMS_KEY_ARN" --key-spec AES_256 \
  --encryption-context multica:purpose=data-encryption-key,multica:key_id=1 \
  --query CiphertextBlob --output text   # base64; store the decoded bytes
```

Every server process:

- loads and unwraps every key at startup (one `kms:Decrypt` per key) and keeps
  them in memory only;
- polls the table every `MULTICA_DATA_KEY_RELOAD_INTERVAL` (default `1h`)
  and unwraps only keys it has not seen. After a failed poll, or while a row in
  the table is not unwrapped, it polls again every minute;
- reloads the table immediately when it reads a value whose key id it does not
  hold (at most once every 10 seconds; concurrent reads share one reload), so a
  value sealed by a replica that already picked up a new key opens everywhere;
- reads the table over a separate connection, outside the `DATABASE_MAX_CONNS`
  pool, so a reload never waits for requests that hold that pool. It is one
  extra connection per process, opened for a load and closed after about a
  minute idle;
- seals new values with the newest key it has loaded. If the newest key in the
  table does not unwrap (KMS refused it), the replica keeps sealing with the
  previous key, logs `the newest key is not loaded` and retries every minute;
- fails writes (retryably) instead of storing plaintext when the table holds
  keys but none of them unwraps in this process;
- logs `data keys loaded` with `latest_key_id` whenever its key set changes.

Reading a value whose key is in the table but not loaded yet (or newer than
every key the replica has seen) is temporary: a task claim in that state is
returned to the queue. A value naming a key id that was never in the table,
although newer ids are, is corrupt (the table is append-only), and the task
fails before launch.

A replica started without `MULTICA_DATA_KEY_KMS_KEY_ID` while the table is empty
checks the table every 5 minutes; once a key appears it shuts down, and the
restart fails the startup check below, so a misconfigured replica crash-loops
instead of writing plaintext next to sealed values.

The server needs only `kms:Decrypt` on the pinned key. The key policy should
require `kms:EncryptionContext:multica:purpose = data-encryption-key`.

| Variable | Meaning |
|---|---|
| `MULTICA_DATA_KEY_KMS_KEY_ID` | Enables encryption and pins the KMS key ARN every wrapped key must decrypt under. Unset: plaintext storage. |
| `MULTICA_DATA_KEY_RELOAD_INTERVAL` | Key table poll interval, at least `1m`. Default `1h`. |
| `MULTICA_AGENT_SECRET_WRITE_MODE` | `sealed` (default) or `plaintext`. `plaintext` still reads sealed values. |
| `MULTICA_ALLOW_PROCESS_DUMP` | `true` turns off the startup hardening that disables core dumps and marks the process non-dumpable (Linux). Debugging only. |

Startup checks:

- Not configured, and the table is empty and nothing is sealed: plaintext
  storage with a warning.
- Not configured, but the table holds keys or values are sealed: refuses to
  start.
- Configured with an empty table: plaintext writes with a warning until the
  key service adds a key; refuses to start if values are already sealed.
- Configured, and the table holds keys but none of them unwraps (KMS or the
  server's KMS access is broken): refuses to start. A single row that does not
  unwrap while others do is logged and skipped.

## Rotation

The key service adds a new row (for example monthly). Within one poll interval
every replica seals new values with it. Values sealed with older keys are not
rewritten; they keep opening with the key named in their header.

If a key is suspected to be exposed:

1. Have the key service add a new key.
2. Confirm every replica switched: each one logs `data keys loaded` with the
   new `latest_key_id` within one poll interval (or restart them). A replica
   that logs `the newest key is not loaded` is still sealing with the old key;
   fix it (usually the KMS key policy) before the next step.
3. `./agent_secrets reencrypt` reseals every value that is not under the newest
   key, including the MCP overlays of tasks that have not finished. It logs the
   `target_key_id` it writes with, and refuses to start if the process running
   it could not load the newest key in the table, so it never rewrites values
   under the key being replaced. `encrypt` applies the same check. It is
   conditional per row and can be rerun; `raced` rows are picked up by the next
   run.
4. `./agent_secrets status` shows sealed values per key id; the old id should
   have none left. Its row stays in the table: keys are never deleted.

## Rollout

1. Deploy this build with `MULTICA_DATA_KEY_KMS_KEY_ID`. With the table
   still empty nothing is sealed, so instances of the previous build keep
   working during the rollout.
2. When every instance runs this build, have the key service add the first key.
3. Confirm every replica logged `data keys loaded` with that `latest_key_id`
   (within one poll interval, or restart them). Until then a replica may still
   write plaintext.
4. Run `./agent_secrets encrypt` once to seal every existing plaintext value,
   including the MCP overlays of tasks that have not finished, then
   `./agent_secrets status` to confirm every `*_plaintext` count is 0. Rerun
   `encrypt` if it reports `raced` rows.

`agent_secrets status` needs no KMS access and prints counts only.

## Rollback

- To this build in `plaintext` write mode: set `MULTICA_AGENT_SECRET_WRITE_MODE=plaintext`.
- To a build without this feature: run `./agent_secrets decrypt` with the KMS
  configuration still in place, check `./agent_secrets status` shows no sealed
  values, then deploy the old build. Migrations 759, 760 and 1069 refuse to roll
  back while sealed values exist.

## Launch arguments

`custom_args` values that look like credentials (`--api-key=…`, `--token …`,
`TOKEN=…`, well-known token prefixes) are returned as `****` to callers who
cannot see agent MCP config, with `custom_args_redacted: true`. Sending a list
back with those masks unchanged keeps the stored values. A mask that matches
nothing stored is rejected. Runtime profile `fixed_args` are shared by every
agent on the runtime and readable by every member, so credential-looking values
are rejected there: use agent environment variables instead.
