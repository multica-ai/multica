-- Platform-agnostic inbound channel queries (MUL-3515). These operate on
-- the channel_* tables created in migration 124. Each installation carries
-- a `channel_type` discriminator and a JSONB `config` blob for
-- platform-specific identifiers/credentials; the cross-platform columns
-- stay flat. The Go layer owns building/parsing config — these queries
-- treat it as opaque JSON except for the routing index on config->>'app_id'.
--
-- No foreign keys exist on these tables (MUL-3515 §4): the integrity the
-- old composite FKs enforced (binding workspace matches installation;
-- binding dies with membership / chat_session) is maintained in the
-- application layer via the membership check in the inbound identity step
-- and the *DeleteChannel*BindingsBy* cleanup queries below.

-- =====================
-- channel_installation
-- =====================

-- name: UpsertChannelInstallation :one
-- Install / re-install path. `config` is the opaque per-channel JSONB the
-- Go layer assembles (for feishu: app_id, app_secret_encrypted, tenant_key,
-- bot_open_id, bot_union_id, region). Re-installing the same agent on the
-- same channel_type replaces the whole config and forces status back to
-- 'active'. The conflict key is (workspace_id, agent_id, channel_type) so an
-- agent may hold one installation per channel_type (feishu + slack + ...)
-- without one install clobbering another. The WS lease is intentionally NOT
-- reset here — the inbound hub owns lease lifecycle.
INSERT INTO channel_installation (
    workspace_id, agent_id, channel_type, config, installer_user_id
) VALUES (
    $1, $2, $3, $4, $5
)
ON CONFLICT (workspace_id, agent_id, channel_type) DO UPDATE SET
    channel_type      = EXCLUDED.channel_type,
    config            = EXCLUDED.config,
    installer_user_id = EXCLUDED.installer_user_id,
    status            = 'active',
    installed_at      = now(),
    updated_at        = now()
RETURNING *;

-- name: GetChannelInstallation :one
-- Scoped by channel_type: a per-channel caller (e.g. the Feishu store)
-- must never resolve another channel's installation by guessing its UUID.
SELECT * FROM channel_installation
WHERE id = sqlc.arg('id') AND channel_type = sqlc.arg('channel_type');

-- name: GetChannelInstallationInWorkspace :one
SELECT * FROM channel_installation
WHERE id = sqlc.arg('id')
  AND workspace_id = sqlc.arg('workspace_id')
  AND channel_type = sqlc.arg('channel_type');

-- name: GetChannelInstallationByAppID :one
-- Inbound routing. The platform event carries only the channel's app
-- identifier (Feishu app_id); the dispatcher's installation resolver routes
-- on (channel_type, config->>'app_id'). Backed by the functional unique
-- index idx_channel_installation_type_appid.
--
-- Both params are named + explicitly typed: `config ->> 'app_id'` makes sqlc
-- attribute a bare `$2` to the JSONB `config` column (it would emit
-- `Config []byte`), so we pin the app_id arg to ::text to get AppID string.
SELECT * FROM channel_installation
WHERE channel_type = sqlc.arg('channel_type')
  AND config ->> 'app_id' = sqlc.arg('app_id')::text;

-- name: GetChannelInstallationOwnerByAppID :one
-- Identifies the LIVE owner of a (channel_type, config->>'app_id') routing slot
-- so the install path can refuse a rebind with an ACCURATE message instead of the
-- old catch-all "connected to a different Multica workspace". Meant to be read
-- only after ReclaimDeadChannelInstallationByAppID has removed every DEAD owner,
-- so a returned row is a live active owner. `agent_archived` distinguishes an
-- archived (reversible) owner — its bot stays owned, recovered by unarchiving the
-- agent or disconnecting the bot — from a plain active one. The JOIN drops a row
-- whose agent no longer exists (an orphan the reclaim gate should already have
-- cleared), so a missing row (pgx.ErrNoRows) means "no live owner". The caller
-- reads agent_archived_at.Valid to tell an archived (reversible) owner apart.
SELECT ci.workspace_id, ci.agent_id, a.archived_at AS agent_archived_at
FROM channel_installation ci
JOIN agent a ON a.id = ci.agent_id
WHERE ci.channel_type = sqlc.arg('channel_type')
  AND ci.config ->> 'app_id' = sqlc.arg('app_id')::text;

-- name: LockChannelInstallationAppIDSlot :exec
-- Serializes everything an install does to one (channel_type, config->>'app_id')
-- routing slot: read the current owner, decide, reclaim, upsert. Taken as the
-- first statement of the install transaction and released by COMMIT/ROLLBACK,
-- so the owner read below cannot go stale under a concurrent install or
-- reconnect — a plain read-then-write leaves a TOCTOU window in which two
-- callers both see "no live owner" and both go on to touch the slot.
--
-- Two-key form: the first key namespaces by channel so a feishu app_id and a
-- wecom bot id that hash alike do not serialize against each other. hashtext
-- collisions inside one channel only cost extra serialization, never
-- correctness. pg_advisory_xact_lock (not pg_try_) so a second caller waits
-- its turn rather than failing.
SELECT pg_advisory_xact_lock(
    hashtext(sqlc.arg('channel_type')::text),
    hashtext(sqlc.arg('app_id')::text)
);

-- name: GetChannelInstallationSlotOwnerByAppID :one
-- Everything the install path needs to classify the current holder of a
-- (channel_type, config->>'app_id') slot BEFORE it acts on it, in one read.
-- Distinct from GetChannelInstallationOwnerByAppID, which is the after-the-fact
-- "name the conflict" read and INNER JOINs the agent away.
--
-- Here the joins are LEFT so an ORPHAN row survives the read: with no FKs
-- (MUL-3515 §4) an installation outlives a deleted workspace or agent, and the
-- caller has to tell "orphan, reclaimable" apart from "live owner, refuse".
-- workspace_exists / agent_exists carry that; status and agent_archived_at
-- carry the rest of ReclaimDeadChannelInstallationByAppID's own definition of
-- dead, so the caller can predict what the reclaim would do without running it.
-- pgx.ErrNoRows means the slot is free.
SELECT ci.id, ci.workspace_id, ci.agent_id, ci.status,
       a.archived_at AS agent_archived_at,
       (a.id IS NOT NULL)::boolean AS agent_exists,
       (w.id IS NOT NULL)::boolean AS workspace_exists
FROM channel_installation ci
LEFT JOIN agent a ON a.id = ci.agent_id
LEFT JOIN workspace w ON w.id = ci.workspace_id
WHERE ci.channel_type = sqlc.arg('channel_type')
  AND ci.config ->> 'app_id' = sqlc.arg('app_id')::text;

-- name: ReclaimDeadChannelInstallationByAppID :one
-- Rebind cleanup gate. Frees the (channel_type, config->>'app_id') routing slot
-- so a valid new agent can (re)bind a bot whose previous owner is DEAD, and, in
-- the same statement, clears every application-owned dependent row of the removed
-- installation (channel_* has no FK/cascade, MUL-3515 §4). Returns the removed id
-- (pgx.ErrNoRows when nothing was dead — a no-op the caller treats as success).
--
-- "Dead" is exactly one of:
--   1. a REVOKED placeholder held by ANY agent OTHER than the caller's own
--      (workspace, agent) pair. Disconnect only flips status to 'revoked' — no
--      product path ever hard-deletes the row — so a revoked row would otherwise
--      pin the bot's app_id slot forever with no self-serve recovery, even across
--      workspaces (workspace A disconnects; workspace B, which proves control by
--      holding the same app credentials, rebinds). Revoke is the owner's explicit
--      "I'm done with this bot", so any revoked row is reclaimable — only the
--      caller's OWN revoked row is spared (reactivated in place; see below).
--   2. an ORPHAN whose owning workspace OR agent row no longer exists — the
--      workspace was deleted, or the agent was hard-deleted on runtime teardown.
--      With no FK the installation outlives its owner and keeps occupying the
--      app_id slot: the "ghost binding" that made a bot un-rebindable (#4810).
--
-- Deliberately NOT dead (the caller refuses these with an accurate conflict):
--   - the SAME agent's own revoked row (agent_id = @agent_id): the upsert
--     reactivates it in place, preserving its installation_id and every binding;
--   - a live ACTIVE owner whose agent still exists — INCLUDING an ARCHIVED agent:
--     archive is reversible, so its bot stays owned rather than being silently
--     stolen. Only a hard delete frees the slot.
--
-- The guard lives in the DELETE predicate (not a prior SELECT) so under READ
-- COMMITTED the row is re-checked at execution (EvalPlanQual): a concurrent
-- same-agent reconnect that flips the revoked row back to 'active' first makes
-- the predicate re-check fail, this deletes nothing, and no dependents are
-- touched — closing the read-then-delete TOCTOU. Dependent cleanup keys off the
-- actually-deleted id (the `dead` CTE), so it runs ONLY for a row this statement
-- removed. The (channel_type, app_id) unique index guarantees at most one match.
WITH dead AS (
    DELETE FROM channel_installation ci
    WHERE ci.channel_type = sqlc.arg('channel_type')
      AND ci.config ->> 'app_id' = sqlc.arg('app_id')::text
      AND (
            (ci.status = 'revoked'
                AND NOT (ci.workspace_id = sqlc.arg('workspace_id')
                         AND ci.agent_id = sqlc.arg('agent_id')))
         OR NOT EXISTS (SELECT 1 FROM workspace w WHERE w.id = ci.workspace_id)
         OR NOT EXISTS (SELECT 1 FROM agent a WHERE a.id = ci.agent_id)
      )
    RETURNING ci.id
),
cleared_dingtalk_group_presence AS (
    DELETE FROM dingtalk_group_presence WHERE installation_id IN (SELECT id FROM dead)
),
cleared_dingtalk_bot_identity AS (
    DELETE FROM dingtalk_bot_identity WHERE installation_id IN (SELECT id FROM dead)
),
cleared_dingtalk_group_routes AS (
    DELETE FROM dingtalk_group_route WHERE installation_id IN (SELECT id FROM dead)
),
cleared_task_deliveries AS (
    DELETE FROM channel_task_delivery WHERE installation_id IN (SELECT id FROM dead)
),
cleared_outbound_messages AS (
    DELETE FROM channel_outbound_message WHERE installation_id IN (SELECT id FROM dead)
),
cleared_reply_deliveries AS (
    DELETE FROM channel_reply_delivery WHERE installation_id IN (SELECT id FROM dead)
),
cleared_chat_sessions AS (
    DELETE FROM channel_chat_session_binding
    WHERE installation_id IN (SELECT id FROM dead)
    RETURNING chat_session_id
),
cleared_chat_contexts AS (
    -- A revoked installation can still own preserved Chat history and an
    -- in-flight task snapshot. Remove only generations whose Chat was already
    -- cascade-deleted by an earlier orphan teardown.
    DELETE FROM channel_chat_context_generation AS generation
    WHERE generation.chat_session_id IN (SELECT chat_session_id FROM cleared_chat_sessions)
      AND NOT EXISTS (
          SELECT 1 FROM chat_session AS session
          WHERE session.id = generation.chat_session_id
      )
),
cleared_outbound_cards AS (
    -- channel_outbound_card_message is keyed by chat_session_id (no installation_id,
    -- no FK), so it is reached through the just-removed chat-session bindings. On an
    -- orphan reclaim the chat_session row itself is already cascade-gone, but its
    -- binding survived and still carries the id — the only reliable link back.
    DELETE FROM channel_outbound_card_message
    WHERE chat_session_id IN (SELECT chat_session_id FROM cleared_chat_sessions)
),
cleared_binding_tokens AS (
    DELETE FROM channel_binding_token
    WHERE installation_id IN (SELECT id FROM dead)
),
cleared_user_bindings AS (
    DELETE FROM channel_user_binding
    WHERE installation_id IN (SELECT id FROM dead)
),
cleared_inbound_dedup AS (
    DELETE FROM channel_inbound_message_dedup
    WHERE installation_id IN (SELECT id FROM dead)
),
detached_audit AS (
    -- Reclaim keeps the DETACH semantics: the workspace still exists, so a
    -- NULL-installation audit row stays meaningful for operator triage. The hard-
    -- delete paths (DeleteWorkspace / runtime teardown) purge audit outright.
    UPDATE channel_inbound_audit SET installation_id = NULL
    WHERE installation_id IN (SELECT id FROM dead)
)
SELECT id FROM dead;

-- name: ClearChannelInstallationBotScopedRows :one
-- Bot-swap cleanup. Pointing an existing installation at a DIFFERENT bot keeps
-- the installation row and its id — UpsertChannelInstallation conflicts on
-- (workspace_id, agent_id, channel_type) and only rewrites config — so every
-- dependent row keyed on installation_id survives into a bot it does not belong
-- to. This clears the ones that are scoped to the OLD bot (#6547).
--
-- Why they are invalid rather than merely stale: a WeCom aibot userid is
-- anonymized per (bot, user), so a carried-over channel_user_binding addresses
-- the new bot with an id from a namespace it does not share — Outbound's inbox
-- push resolves the sender by installation_id (reused, hence the LIVE new bot)
-- and then sends to the OLD bot's userid. The same reasoning covers a p2p chat
-- binding, whose channel_chat_id IS that userid, and every queued outbound row
-- carrying one.
--
-- The installation itself, and the audit trail beneath it, deliberately stay:
-- the row is the same connection under new credentials, and a channel_inbound_
-- audit row still records something an operator can act on. Reclaim DETACHes
-- audit only because the installation is going away, which here it is not.
--
-- chat_session is likewise NOT touched. Deleting the binding detaches the WeCom
-- route from the Chat, the same shape a disconnect leaves behind; the Chat and
-- its history are the user's work product and outlive whichever bot carried
-- them. channel_outbound_card_message has no installation_id and no FK, so it
-- is reached through the just-removed bindings — the only link back — and goes
-- because the platform message ids on it belong to the old bot.
--
-- Returns what it removed. A queued channel_task_delivery is a RUNNING task's
-- answer: processEvent finds no row and returns nil, so the answer is dropped
-- with no counter and no log line of its own. Deleting it is still right — the
-- address on it is the old bot's userid and unreachable either way — but
-- whoever is waiting for that answer deserves one line saying where it went.
-- channel_outbound_message is counted for the same reason and not because it is
-- expected to be non-zero: a dropped queued send is a reply that never arrives,
-- and a count nobody has to read costs nothing next to guessing later.
WITH cleared_chat_sessions AS (
    DELETE FROM channel_chat_session_binding AS binding
    WHERE binding.installation_id = @installation_id
    RETURNING binding.chat_session_id
),
cleared_outbound_cards AS (
    DELETE FROM channel_outbound_card_message AS card
    WHERE card.chat_session_id IN (SELECT chat_session_id FROM cleared_chat_sessions)
    RETURNING card.id
),
cleared_task_deliveries AS (
    DELETE FROM channel_task_delivery AS delivery
    WHERE delivery.installation_id = @installation_id
    RETURNING delivery.task_id
),
cleared_outbound_messages AS (
    DELETE FROM channel_outbound_message AS outbound
    WHERE outbound.installation_id = @installation_id
    RETURNING outbound.channel_message_id
),
cleared_binding_tokens AS (
    DELETE FROM channel_binding_token AS token
    WHERE token.installation_id = @installation_id
    RETURNING token.token_hash
),
cleared_inbound_dedup AS (
    DELETE FROM channel_inbound_message_dedup AS dedup
    WHERE dedup.installation_id = @installation_id
    RETURNING dedup.message_id
),
cleared_user_bindings AS (
    DELETE FROM channel_user_binding AS user_binding
    WHERE user_binding.installation_id = @installation_id
    RETURNING user_binding.id
)
SELECT
    (SELECT count(*) FROM cleared_user_bindings)::bigint AS user_bindings,
    (SELECT count(*) FROM cleared_chat_sessions)::bigint AS chat_session_bindings,
    (SELECT count(*) FROM cleared_task_deliveries)::bigint AS task_deliveries,
    (SELECT count(*) FROM cleared_outbound_messages)::bigint AS outbound_messages;

-- name: ClearPreviousBotMessageState :exec
-- Bot-swap cleanup for a platform whose message ids are numbered per bot
-- (Telegram private chats and basic groups). Connecting a different bot to an
-- agent keeps the installation row, so every row holding one of the previous
-- bot's message ids would be read as if the new bot had sent or received it:
-- processed messages would make the new bot's look like duplicates, and an
-- unfinished reply would edit or reply to a message number that means
-- something else, or nothing, to the new bot. Run it before the upsert: it
-- compares the stored app_id with the new one, and does nothing when the same
-- bot is connected again.
--
-- An unfinished reply is settled rather than deleted, so a process still
-- holding its lease sees the turn is over and stops; the answer stays in the
-- Multica chat. A queued task delivery is deleted, as on the other channels'
-- bot swap. User and chat bindings stay, because Telegram user and chat ids are
-- the same for every bot.
WITH previous AS (
    SELECT installation.id
    FROM channel_installation AS installation
    WHERE installation.workspace_id = @workspace_id
      AND installation.agent_id = @agent_id
      AND installation.channel_type = @channel_type
      AND installation.config ->> 'app_id' IS DISTINCT FROM @new_app_id::text
),
cleared_inbound_dedup AS (
    DELETE FROM channel_inbound_message_dedup AS dedup
    WHERE dedup.installation_id IN (SELECT id FROM previous)
),
cleared_task_deliveries AS (
    DELETE FROM channel_task_delivery AS delivery
    WHERE delivery.installation_id IN (SELECT id FROM previous)
)
UPDATE channel_reply_delivery AS reply
SET phase = 'settled',
    settled_reason = 'bot_swapped',
    owner_token = NULL,
    owner_expires_at = NULL,
    updated_at = now()
WHERE reply.installation_id IN (SELECT id FROM previous)
  AND reply.phase <> 'settled';

-- name: DeleteChannelInstallationsBySystemRuntimeAgents :exec
-- Application-layer replacement for the (deliberately absent, MUL-3515 §4)
-- workspace/agent ON DELETE CASCADE: on runtime teardown, before the system
-- agents are hard-deleted, remove every channel installation they own — plus all
-- of each installation's dependent rows — so no orphaned installation keeps
-- occupying its bot's (channel_type, app_id) routing slot after its agent is gone
-- (#4810). MUST run in the same tx as, and BEFORE, the system agents are deleted
-- (deleteRuntimeSystemAgents).
-- Mirrors the agent hard-delete predicate (runtime_id, kind = 'system') exactly.
--
-- Scoped to kind = 'system' since MUL-5559: a user agent now survives its
-- runtime's deletion as an unbound agent, so tearing down its installations
-- here would take a working bot away from an agent that is still there.
WITH system_agents AS (
    SELECT system_agent.id FROM agent AS system_agent
    WHERE system_agent.runtime_id = sqlc.arg('runtime_id') AND system_agent.kind = 'system'
),
doomed_sessions AS (
    SELECT id FROM chat_session
    WHERE agent_id IN (SELECT id FROM system_agents)
),
doomed AS (
    SELECT id FROM channel_installation
    WHERE agent_id IN (SELECT id FROM system_agents)
),
cleared_dingtalk_group_presence AS (
    DELETE FROM dingtalk_group_presence WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_dingtalk_bot_identity AS (
    DELETE FROM dingtalk_bot_identity WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_dingtalk_group_routes AS (
    DELETE FROM dingtalk_group_route WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_reply_deliveries AS (
    DELETE FROM channel_reply_delivery WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_task_deliveries AS (
    DELETE FROM channel_task_delivery WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_outbound_messages AS (
    DELETE FROM channel_outbound_message WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_chat_sessions AS (
    DELETE FROM channel_chat_session_binding WHERE installation_id IN (SELECT id FROM doomed)
    RETURNING chat_session_id
),
cleared_chat_contexts AS (
    -- One array, not two IN (subquery) arms under OR, which no index can serve.
    DELETE FROM channel_chat_context_generation
    WHERE chat_session_id = ANY(ARRAY(
        SELECT chat_session_id FROM cleared_chat_sessions
        UNION ALL
        SELECT id FROM doomed_sessions
    ))
),
cleared_outbound_cards AS (
    -- Reach channel_outbound_card_message (keyed by chat_session_id, no FK)
    -- through the just-removed chat-session bindings, same as the reclaim path.
    DELETE FROM channel_outbound_card_message
    WHERE chat_session_id IN (SELECT chat_session_id FROM cleared_chat_sessions)
),
cleared_binding_tokens AS (
    DELETE FROM channel_binding_token WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_user_bindings AS (
    DELETE FROM channel_user_binding WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_inbound_dedup AS (
    DELETE FROM channel_inbound_message_dedup WHERE installation_id IN (SELECT id FROM doomed)
),
cleared_audit AS (
    -- Hard delete: purge audit rows rather than detaching them into permanently
    -- unattributable NULL rows (channel_inbound_audit has no workspace_id / reaper).
    DELETE FROM channel_inbound_audit WHERE installation_id IN (SELECT id FROM doomed)
)
DELETE FROM channel_installation WHERE id IN (SELECT id FROM doomed);

-- name: ListChannelInstallationsByWorkspace :many
-- Scoped by channel_type so a per-channel management surface (e.g. the Lark
-- installation list) only ever sees its own platform's installations.
SELECT * FROM channel_installation
WHERE workspace_id = sqlc.arg('workspace_id')
  AND channel_type = sqlc.arg('channel_type')
ORDER BY created_at ASC;

-- name: ListActiveChannelInstallations :many
-- Boot path for a per-channel-type inbound hub: every active installation of
-- the given channel_type, so a hub claims leases and opens connections only
-- for its own platform and never supervises another channel's installation.
--
-- The JOINs require the owning workspace and agent rows to still exist.
-- channel_installation has no FK (MUL-3515 §4), so unlike the old
-- lark_installation (which cascaded away on workspace/agent deletion) an
-- installation can be orphaned when its workspace is deleted or its agent is
-- hard-deleted (e.g. runtime teardown). Without this guard the hub would keep
-- opening a WebSocket for a bot whose workspace/agent is gone. The JOIN matches
-- the old ON DELETE CASCADE semantics: it filters on row existence, not agent
-- archival, so an archived-but-present agent's installation is still listed.
SELECT ci.* FROM channel_installation ci
JOIN workspace w ON w.id = ci.workspace_id
JOIN agent a ON a.id = ci.agent_id
WHERE ci.status = 'active'
  AND ci.channel_type = sqlc.arg('channel_type')
ORDER BY ci.created_at ASC;

-- name: ListAllActiveChannelInstallations :many
-- Boot path for the channel-agnostic engine Supervisor (MUL-3620): every
-- active installation across ALL channel types, so one Supervisor drives every
-- platform's connections rather than a per-platform hub. This is the de-
-- hardcoded counterpart of ListActiveChannelInstallations — the Supervisor
-- routes each row to its registered channel.Factory by channel_type, so it
-- never needs to know which platforms exist. Same orphan guard as the per-type
-- query: the workspace + agent JOINs drop installations whose owning rows are
-- gone (channel_installation has no FK, MUL-3515 §4), matching the old ON
-- DELETE CASCADE semantics (row existence, not agent archival).
SELECT ci.* FROM channel_installation ci
JOIN workspace w ON w.id = ci.workspace_id
JOIN agent a ON a.id = ci.agent_id
WHERE ci.status = 'active'
ORDER BY ci.created_at ASC;

-- name: SetChannelInstallationStatus :exec
UPDATE channel_installation
SET status = $2, updated_at = now()
WHERE id = $1;

-- name: SetChannelInstallationGroupOpenAccess :one
-- Turns the installation's group open access on or off. Scoped by workspace and
-- channel_type like every other per-channel lookup, so a caller cannot flip
-- another workspace's or another platform's installation by guessing its id.
UPDATE channel_installation
SET group_open_access_enabled   = @enabled,
    group_open_access_updated_at = now(),
    group_open_access_updated_by = @updated_by,
    updated_at                   = now()
WHERE id = @id
  AND workspace_id = @workspace_id
  AND channel_type = @channel_type
RETURNING *;

-- name: BackfillChannelInstallationRegionToFeishuLark :execrows
-- Operator repair, feishu-only: flip every feishu installation still
-- carrying region='feishu' to 'lark'. Called only on deployments whose
-- legacy global base-URL override pointed at Lark international. Idempotent.
UPDATE channel_installation
SET config     = jsonb_set(config, '{region}', '"lark"'),
    updated_at = now()
WHERE channel_type = 'feishu'
  AND config ->> 'region' = 'feishu';

-- name: AcquireChannelWSLease :one
-- Atomically claims the WebSocket lease. CAS predicate accepts when no
-- holder exists, the holder expired, or the holder is us (renewal).
UPDATE channel_installation
SET ws_lease_token       = sqlc.arg('new_token'),
    ws_lease_expires_at  = sqlc.arg('new_expires_at'),
    updated_at           = now()
WHERE id = sqlc.arg('id')
  AND status = 'active'
  AND (
        ws_lease_token IS NULL
        OR ws_lease_expires_at < now()
        OR ws_lease_token = sqlc.arg('new_token')
  )
RETURNING *;

-- name: ReleaseChannelWSLease :exec
-- Drops the lease iff we are still the holder.
UPDATE channel_installation
SET ws_lease_token      = NULL,
    ws_lease_expires_at = NULL,
    updated_at          = now()
WHERE id = $1
  AND ws_lease_token = sqlc.arg('current_token');

-- =====================
-- channel_user_binding
-- =====================

-- name: CreateChannelUserBinding :one
-- Records that a platform user id (per-installation; Feishu open_id) maps
-- to a Multica user. The old composite member-FK is gone, so this no
-- longer fails when the redeemer is not a workspace member — the caller
-- (BindingTokenService.RedeemAndBind) validates membership explicitly
-- before calling. ON CONFLICT DO UPDATE is still gated on multica_user_id
-- matching, so a second redeemer cannot steal an already-bound user id;
-- a cross-user conflict updates zero rows and the caller maps that to
-- ErrBindingAlreadyAssigned. config carries secondary identity (union_id) and
-- the platform display name (display_name) when they are known.
INSERT INTO channel_user_binding (
    workspace_id, multica_user_id, installation_id,
    channel_type, channel_user_id, config
) VALUES (
    $1, $2, $3, $4, $5, $6
)
ON CONFLICT (installation_id, channel_user_id) DO UPDATE SET
    -- jsonb_strip_nulls(EXCLUDED.config) preserves the old lark semantics
    -- `union_id = COALESCE(EXCLUDED.union_id, lark_user_binding.union_id)`:
    -- a re-bind that carries `{"union_id": null}` (or omits the key) must NOT
    -- erase a union_id we already captured. Only non-null incoming keys win.
    config   = channel_user_binding.config || jsonb_strip_nulls(EXCLUDED.config),
    bound_at = now()
WHERE channel_user_binding.multica_user_id = EXCLUDED.multica_user_id
RETURNING *;

-- name: GetChannelUserBindingByUserID :one
-- The inbound identity lookup: does this platform user id map to a Multica
-- user for this installation? With the member-FK removed, a row's
-- existence no longer proves current workspace membership — the dispatcher
-- re-checks membership after this lookup.
SELECT * FROM channel_user_binding
WHERE installation_id = $1 AND channel_user_id = $2;

-- name: FindChannelBindingForMember :one
-- Outbound notification lookup: given a Multica member and a channel_type,
-- return the (installation, channel_user_id) that outbound push should
-- target. The wecom smart-bot inbox-notification path uses this to decide
-- whether to deliver via the bot at all — no row means "unbound member,
-- fall back to the legacy path (TOF/RTX)".
--
-- If a member has bound multiple installations of the same channel_type in
-- one workspace (multi-bot org), the most-recently-bound wins — matches
-- FindReusableChannelUserBinding's tiebreak so the two lookups agree.
SELECT b.* FROM channel_user_binding b
JOIN channel_installation ci ON ci.id = b.installation_id
WHERE b.workspace_id = sqlc.arg('workspace_id')
  AND b.multica_user_id = sqlc.arg('multica_user_id')
  AND b.channel_type = sqlc.arg('channel_type')
  AND ci.status = 'active'
ORDER BY b.bound_at DESC
LIMIT 1;

-- name: FindChannelBindingForMemberOnAgentInstallation :one
-- Agent-attributed notification lookup: the same member lookup as
-- FindChannelBindingForMember, pinned to the ONE installation the agent whose
-- activity raised the notification owns.
--
-- Why this exists. FindChannelBindingForMember answers by the
-- RECIPIENT alone, so in a multi-bot org — one bot per agent, several of them
-- bound by the same person — every notification a member receives is pushed
-- through whichever bot they bound most recently, no matter which agent the
-- notification is about. The recipient reads three agents' activity as if it
-- all came from one of them. Pinning the lookup to the acting agent's bot is
-- what makes the notification follow the bot↔agent mapping the sender is
-- reading.
--
-- The tiebreak stays for the case where one member holds two channel users on
-- the same bot (two WeCom accounts, one Multica account): both rows answer,
-- and `:one` cannot take more than one, so the newest binding wins here
-- exactly as it does in the recipient-wide lookup.
--
-- channel_type is named once and used for both columns: the installation's
-- own discriminator and the binding's must agree, or installs of two
-- platforms could cross-answer here.
SELECT b.* FROM channel_user_binding b
JOIN channel_installation ci ON ci.id = b.installation_id
WHERE b.workspace_id = sqlc.arg('workspace_id')
  AND b.multica_user_id = sqlc.arg('multica_user_id')
  AND b.channel_type = sqlc.arg('channel_type')
  AND ci.channel_type = sqlc.arg('channel_type')
  AND ci.agent_id = sqlc.arg('agent_id')
  AND ci.status = 'active'
ORDER BY b.bound_at DESC
LIMIT 1;

-- name: FindReusableChannelUserBinding :one
-- Cross-installation account-link reuse (MUL-3911). When a platform user
-- messages an installation they have NOT linked, but the SAME user id is already
-- bound to ANOTHER installation in the SAME Multica workspace + SAME Slack team,
-- the inbound identity step reuses that link instead of re-prompting. Slack user
-- ids are stable within a team, so an identical channel_user_id denotes the same
-- human across that team's apps. The match is fenced to one workspace AND one
-- team (installation config->>'team_id'): a Slack team can be connected to two
-- different Multica workspaces, and a user may hold different Multica accounts in
-- each, so reuse must cross neither boundary. Most-recently-bound wins. The
-- caller re-checks membership and materializes a fresh per-installation binding.
--
-- team_id is pinned ::text so sqlc types the arg as a string instead of
-- attributing the bare param to the JSONB config column (mirrors
-- GetChannelInstallationByAppID's app_id cast).
SELECT b.* FROM channel_user_binding b
JOIN channel_installation ci ON ci.id = b.installation_id
WHERE b.workspace_id = sqlc.arg('workspace_id')
  AND b.channel_type = sqlc.arg('channel_type')
  AND b.channel_user_id = sqlc.arg('channel_user_id')
  AND ci.config ->> 'team_id' = sqlc.arg('team_id')::text
ORDER BY b.bound_at DESC
LIMIT 1;

-- name: DeleteChannelUserBindingsByWorkspaceMember :exec
-- Application-layer integrity (replaces the old member-FK ON DELETE
-- CASCADE): prune every binding for a user who has been removed from a
-- workspace, across all installations in that workspace.
DELETE FROM channel_user_binding
WHERE workspace_id = $1 AND multica_user_id = $2;

-- name: ListChannelUserBindingsForUser :many
-- The chat accounts linked to one Multica user, across workspaces, for the
-- list in their own settings.
SELECT
    b.id,
    b.workspace_id,
    b.channel_type,
    b.channel_user_id,
    COALESCE(b.config ->> 'display_name', '')::text AS channel_user_name,
    b.bound_at,
    w.name AS workspace_name,
    COALESCE(a.name, '')::text AS agent_name
FROM channel_user_binding b
JOIN workspace w ON w.id = b.workspace_id
LEFT JOIN channel_installation ci ON ci.id = b.installation_id
LEFT JOIN agent a ON a.id = ci.agent_id
WHERE b.multica_user_id = $1
ORDER BY b.bound_at DESC, b.id;

-- name: UnlinkChannelUserBinding :many
-- Unlinks one of the caller's own chat accounts and returns every binding that
-- went. No rows means the binding does not exist or is someone else's.
--
-- Slack bindings are shared between the bots of a workspace
-- (FindReusableChannelUserBinding), so the caller's bindings for the same
-- Slack account go together; one left behind would restore the link on the
-- next message to any of those bots.
--
-- A direct chat is routed by (installation, chat) alone, so its current route
-- is retired as well. Otherwise the next Multica user this chat account links
-- to would continue the caller's private Chat. The Chat itself is kept. The
-- creator predicate finds the caller's direct Chats without knowing each
-- platform's chat id format; another account they linked to the same bot
-- starts a new Chat on its next message too.
WITH target AS (
    SELECT * FROM channel_user_binding AS chosen
    WHERE chosen.id = sqlc.arg('id') AND chosen.multica_user_id = sqlc.arg('multica_user_id')
), unlinked AS (
    DELETE FROM channel_user_binding AS b
    USING target
    WHERE b.multica_user_id = target.multica_user_id
      AND (
          b.id = target.id
          OR (
              target.channel_type = 'slack'
              AND b.channel_type = target.channel_type
              AND b.workspace_id = target.workspace_id
              AND b.channel_user_id = target.channel_user_id
          )
      )
    RETURNING b.*
), retired_routes AS (
    UPDATE channel_chat_session_binding AS route
    SET retired_at = now(),
        history_end_message_id = route.last_message_id
    FROM unlinked, chat_session AS s
    WHERE route.installation_id = unlinked.installation_id
      AND route.chat_type = 'p2p'
      AND route.retired_at IS NULL
      AND s.id = route.chat_session_id
      AND s.creator_id = unlinked.multica_user_id
)
SELECT workspace_id, installation_id, channel_type FROM unlinked;

-- name: CreateChannelChatSessionBinding :one
-- channel_chat_id is the session-isolation key (one chat_session per
-- (installation_id, channel_chat_id)): Feishu passes the chat id; Slack passes
-- a stable key that, for channels, includes the thread root so each @bot thread
-- is its own session. config carries any platform-specific outbound routing the
-- key alone does not (e.g. Slack's real channel_id when the key is composite);
-- it is opaque to the shared session service.
WITH next_route AS (
    SELECT COALESCE(MAX(route_revision) + 1, 1)::bigint AS route_revision
    FROM channel_chat_session_binding AS existing
    WHERE existing.installation_id = $2 AND existing.channel_chat_id = $4
), binding AS (
INSERT INTO channel_chat_session_binding (
    chat_session_id, installation_id, channel_type, channel_chat_id, chat_type,
    config, route_revision
)
SELECT $1, $2, $3, $4, $5, $6, next_route.route_revision
FROM next_route
RETURNING *
), generation AS (
    INSERT INTO channel_chat_context_generation (chat_session_id, revision)
    SELECT chat_session_id, context_revision FROM binding
)
SELECT * FROM binding;

-- name: CreateChannelChatSessionBindingGeneration :one
WITH next_route AS (
    SELECT GREATEST(
        @route_revision::bigint,
        COALESCE(MAX(route_revision) + 1, 1)::bigint
    ) AS route_revision
    FROM channel_chat_session_binding AS existing
    WHERE existing.installation_id = @installation_id
      AND existing.channel_chat_id = @channel_chat_id
), binding AS (
INSERT INTO channel_chat_session_binding (
    chat_session_id, installation_id, channel_type, channel_chat_id, chat_type,
    config, route_revision, history_start_message_id, history_boundary_pending
) SELECT
    @chat_session_id, @installation_id, @channel_type, @channel_chat_id, @chat_type,
    @config, next_route.route_revision, sqlc.narg('history_start_message_id'), @history_boundary_pending
FROM next_route
RETURNING *
), generation AS (
    INSERT INTO channel_chat_context_generation (
        chat_session_id, revision, history_start_message_id, history_boundary_pending
    )
    SELECT chat_session_id, context_revision, history_start_message_id, history_boundary_pending
    FROM binding
)
SELECT * FROM binding;

-- name: GetChannelChatSessionBinding :one
-- Lookup-by-channel-chat: the inbound dispatcher finds the existing
-- chat_session before deciding whether to create one.
SELECT * FROM channel_chat_session_binding
WHERE installation_id = $1 AND channel_chat_id = $2 AND retired_at IS NULL;

-- name: LockCurrentChannelChatSessionBinding :one
SELECT * FROM channel_chat_session_binding
WHERE installation_id = $1 AND channel_chat_id = $2 AND retired_at IS NULL
FOR UPDATE;

-- name: LockCurrentChannelChatSessionBindingBySession :one
-- Shared append fence. A message may have resolved a Chat immediately before
-- /new retired it; locking only chat_session would then let the stale append
-- land after the route switch. Requiring the binding to remain current makes
-- every adapter retry against the winning generation.
SELECT * FROM channel_chat_session_binding
WHERE chat_session_id = $1 AND retired_at IS NULL
FOR UPDATE;

-- name: RetireChannelChatSessionBinding :one
UPDATE channel_chat_session_binding
SET retired_at = now(),
    history_end_message_id = sqlc.narg('history_end_message_id')
WHERE id = @id AND retired_at IS NULL
RETURNING *;

-- name: GetChannelChatSessionBindingBySession :one
-- Reverse lookup for the outbound patcher: given a chat_session_id, find
-- its channel binding to know which (installation, chat_id) to send to.
-- Scoped by channel_type so a future non-Feishu binding on the same
-- chat_session is never treated as a Feishu reply target.
SELECT * FROM channel_chat_session_binding
WHERE chat_session_id = sqlc.arg('chat_session_id')
  AND channel_type = sqlc.arg('channel_type');

-- name: GetChannelChatSessionBindingBySessionAny :one
-- Channel-agnostic reverse lookup: which channel, if any, is behind this
-- chat_session? UNIQUE (chat_session_id) guarantees at most one row, so a
-- caller that only needs to READ the binding never has to name the channel it
-- is hoping for — and therefore cannot go blind on a channel added later.
-- The channel_type-scoped variant above stays for the outbound senders, which
-- are per-platform by construction and must not deliver into a foreign one.
SELECT * FROM channel_chat_session_binding
WHERE chat_session_id = $1;

-- name: ListChannelChatSessionBindingsBySessions :many
-- Batch projection for Chat list responses. Historical bindings are retained,
-- so retired Chats keep their channel source while only the active generation
-- reports itself as the current route.
SELECT * FROM channel_chat_session_binding
WHERE chat_session_id = ANY(@chat_session_ids::uuid[]);

-- name: UpdateChannelChatSessionBindingReplyTarget :exec
-- Advances the session's latest-trigger cursor, which drives the history
-- boundary bookkeeping below. NOT the outbound reply target: that is frozen
-- per context generation (SetChannelChatContextReplyTarget), because this row
-- only ever remembers the newest trigger and a debounced run can be enqueued
-- after a later generation has already moved it.
WITH current_route AS (
    SELECT current_binding.*
    FROM channel_chat_session_binding AS current_binding
    WHERE current_binding.chat_session_id = sqlc.arg('reply_chat_session_id')
    FOR UPDATE OF current_binding
), closed_previous AS (
    UPDATE channel_chat_session_binding AS previous
    SET history_end_message_id = sqlc.narg('last_message_id')
    FROM current_route AS current
    WHERE current.history_boundary_pending
      AND sqlc.narg('last_message_id')::text IS NOT NULL
      AND previous.installation_id = current.installation_id
      AND previous.channel_chat_id = current.channel_chat_id
      -- Multiple native Slack /new commands can rotate through empty
      -- generations before another public message supplies a platform cursor.
      -- That cursor closes every still-open retired generation.
      AND previous.route_revision < current.route_revision
      AND previous.retired_at IS NOT NULL
      AND previous.history_end_message_id IS NULL
)
UPDATE channel_chat_session_binding AS binding
SET last_message_id = sqlc.narg('last_message_id'),
    last_thread_id  = sqlc.narg('last_thread_id'),
    history_start_message_id = CASE
        WHEN binding.history_boundary_pending
          AND sqlc.narg('last_message_id')::text IS NOT NULL
        THEN sqlc.narg('last_message_id')
        ELSE binding.history_start_message_id
    END,
    history_boundary_pending = CASE
        WHEN sqlc.narg('last_message_id')::text IS NOT NULL THEN FALSE
        ELSE binding.history_boundary_pending
    END
FROM current_route
WHERE binding.id = current_route.id;

-- name: LockChannelChatSessionBindingForContext :one
-- Context mutations acquire this row after chat_session and before any
-- channel_chat_context_generation row. Keeping the statements separate makes
-- the lock order explicit and identical for append, /clear, and task enqueue.
SELECT * FROM channel_chat_session_binding
WHERE chat_session_id = $1
FOR UPDATE;

-- name: ClearChannelChatSessionPendingFreshForRevision :exec
UPDATE channel_chat_session_binding
SET pending_fresh = FALSE
WHERE chat_session_id = @chat_session_id
  AND context_revision = @revision;

-- name: AdvanceChannelChatContextGeneration :one
-- Opens a new agent-visible context while retaining the same Multica Chat.
-- The triggering platform message is the exclusive end of the old generation
-- and, when it has a body, the inclusive start of the new one.
WITH closed AS (
    UPDATE channel_chat_context_generation AS generation
    SET history_end_message_id = sqlc.narg('history_boundary_message_id')
    WHERE generation.chat_session_id = @chat_session_id
      AND generation.revision = @current_revision
), advanced AS (
    UPDATE channel_chat_session_binding AS binding
    SET context_revision = binding.context_revision + 1,
        pending_fresh = TRUE
    WHERE binding.chat_session_id = @chat_session_id
      AND binding.context_revision = @current_revision
    RETURNING binding.*
), opened AS (
    INSERT INTO channel_chat_context_generation (
        chat_session_id, revision, history_start_message_id,
        history_boundary_pending, pending_fresh
    )
    SELECT chat_session_id, context_revision,
           CASE WHEN @has_message_body::boolean THEN sqlc.narg('history_boundary_message_id') END,
           NOT @has_message_body::boolean,
           TRUE
    FROM advanced
    RETURNING *
)
SELECT * FROM opened;

-- name: LockChannelChatContextGenerationByRevision :one
SELECT * FROM channel_chat_context_generation
WHERE chat_session_id = @chat_session_id
  AND revision = @revision
FOR UPDATE;

-- name: ResolveChannelChatContextHistoryStart :exec
UPDATE channel_chat_context_generation
SET history_start_message_id = @history_start_message_id,
    history_boundary_pending = FALSE
WHERE chat_session_id = @chat_session_id
  AND revision = @revision
  AND history_boundary_pending;

-- name: SetChannelChatContextInitiator :one
-- Snapshots the latest authenticated sender whose durable input belongs to a
-- generation. Crash recovery must use this identity rather than the sender of
-- a later generation that happened to re-arm the lost debounce timer.
-- open_access travels with it: a recovered window must still know that the
-- initiator was let in by group open access, so the run does not attach that
-- member's connected apps to a turn a stranger started.
UPDATE channel_chat_context_generation
SET initiator_user_id = @initiator_user_id,
    open_access       = @open_access
WHERE chat_session_id = @chat_session_id
  AND revision = @revision
RETURNING initiator_user_id;

-- name: SetChannelChatContextReplyTarget :exec
-- Snapshots the trigger this generation will be answered on: the message an
-- outbound reply targets, its thread, and the channel-native id of whoever
-- sent it. The sibling of SetChannelChatContextInitiator, and load-bearing for
-- the same reason — a debounced run flushes against ITS generation, which may
-- no longer be the session's newest, so reading the trigger from the session
-- would answer one member's question quoting and @-mentioning another's.
--
-- All three move together in one statement: a sender or thread that described
-- a different message than the reply targets is precisely the cross-attribution
-- this exists to prevent.
UPDATE channel_chat_context_generation
SET last_message_id = sqlc.narg('last_message_id'),
    last_thread_id  = sqlc.narg('last_thread_id'),
    last_sender_id  = sqlc.narg('last_sender_id')
WHERE chat_session_id = @chat_session_id
  AND revision = @revision;

-- name: ClearChannelChatContextPendingFresh :exec
UPDATE channel_chat_context_generation
SET pending_fresh = FALSE
WHERE chat_session_id = @chat_session_id
  AND revision = @revision;

-- name: GetChannelChatContextGeneration :one
SELECT * FROM channel_chat_context_generation
WHERE chat_session_id = @chat_session_id
  AND revision = @revision;

-- name: DeleteChannelChatSessionBindingBySession :exec
-- Application-layer integrity (replaces the old chat_session-FK ON DELETE
-- CASCADE): drop the binding, its immutable delivery/history dependents,
-- and the Chat's context generations.
WITH target AS (
    SELECT binding.id FROM channel_chat_session_binding AS binding
    WHERE binding.chat_session_id = sqlc.arg('chat_session_id')
), cleared_deliveries AS (
    DELETE FROM channel_task_delivery AS delivery WHERE delivery.binding_id IN (SELECT id FROM target)
), cleared_outbound AS (
    DELETE FROM channel_outbound_message AS outbound WHERE outbound.binding_id IN (SELECT id FROM target)
), cleared_reply_deliveries AS (
    DELETE FROM channel_reply_delivery AS reply WHERE reply.binding_id IN (SELECT id FROM target)
), deleted_binding AS (
    DELETE FROM channel_chat_session_binding AS binding WHERE binding.id IN (SELECT id FROM target)
)
DELETE FROM channel_chat_context_generation AS generation
WHERE generation.chat_session_id = sqlc.arg('chat_session_id');

-- name: CreateChannelTaskDeliveryFromSession :one
-- Freezes one task's outbound delivery, from two different sources on purpose.
--
-- ROUTE — chat, type, config, revision — comes from the session binding. It is
-- a property of the session and does not vary by generation.
--
-- TRIGGER — the message an answer quotes, the thread it replies into, and the
-- account it @-mentions — comes from the generation this task answers, NOT
-- from the binding's latest-trigger cursor, which a newer generation may
-- already have advanced past.
--
-- The thread sits with the trigger rather than the route deliberately. For a
-- thread-isolated session (Lark topic, Slack channel thread) the two coincide,
-- so it is easy to mistake the thread for route data — but Slack DMs keep ONE
-- binding per channel while replying into whichever thread the member used
-- (slackSessionRouting), so the binding cursor there names the latest thread,
-- not this run's. Taking it from the generation is correct for both shapes.
--
-- The one exception is the CASE below: when a generation recorded no trigger
-- at all, a thread-isolated binding can still say which thread the session
-- lives in, and must, or the answer surfaces in the parent channel.
--
-- A NULL trigger means "we cannot attribute this run": callers reply without a
-- quote or mention rather than inventing one. INNER JOIN on the generation: a
-- task whose generation row is missing entirely has no context to deliver
-- against at all.
INSERT INTO channel_task_delivery (
    task_id, binding_id, installation_id, channel_type, channel_chat_id, chat_type,
    channel_message_id, channel_thread_id, channel_sender_id, route_revision, config
)
SELECT
    @task_id, binding.id, binding.installation_id, binding.channel_type,
    binding.channel_chat_id, binding.chat_type,
    generation.last_message_id,
    CASE
        -- This generation recorded a trigger, so its thread is authoritative —
        -- including when it is legitimately empty, which is how a Slack DM
        -- answered at top level is distinguished from one answered inside a
        -- thread.
        WHEN generation.last_message_id IS NOT NULL THEN generation.last_thread_id
        -- No trigger: pre-migration, or a generation whose only messages were
        -- channel commands. Recover the thread ONLY for a thread-isolated
        -- binding, where it is a stable property of the session rather than a
        -- moving cursor. Such a binding is exactly the one whose key is the
        -- composite "chat:thread", which is why it carries the real chat id in
        -- its config — the marker every adapter writes (larkSessionRouting,
        -- slackSessionRouting, telegramSessionRouting). Without this, a
        -- recovered pre-migration run in a Slack channel thread or a Telegram
        -- forum topic would answer in the parent conversation.
        WHEN COALESCE(binding.config ->> 'chat_id', binding.config ->> 'channel_id', '')
             NOT IN ('', binding.channel_chat_id) THEN binding.last_thread_id
        -- A non-isolated binding's cursor names whichever thread spoke last,
        -- which is not this run's. Nothing we can justify.
        ELSE NULL
    END,
    generation.last_sender_id,
    binding.route_revision, binding.config
FROM channel_chat_session_binding AS binding
JOIN channel_chat_context_generation AS generation
  ON generation.chat_session_id = binding.chat_session_id
 AND generation.revision = @context_revision
WHERE binding.chat_session_id = @chat_session_id
RETURNING *;

-- name: GetChannelTaskDelivery :one
SELECT * FROM channel_task_delivery WHERE task_id = $1;

-- name: CopyChannelTaskDelivery :exec
INSERT INTO channel_task_delivery (
    task_id, binding_id, installation_id, channel_type, channel_chat_id, chat_type,
    channel_message_id, channel_thread_id, channel_sender_id, route_revision, config
)
SELECT
    @child_task_id, delivery.binding_id, delivery.installation_id, delivery.channel_type, delivery.channel_chat_id, delivery.chat_type,
    delivery.channel_message_id, delivery.channel_thread_id, delivery.channel_sender_id, delivery.route_revision, delivery.config
FROM channel_task_delivery AS delivery
WHERE delivery.task_id = @parent_task_id;

-- =====================
-- channel_outbound_message
-- =====================

-- name: RecordChannelOutboundMessage :exec
INSERT INTO channel_outbound_message (
    installation_id, channel_type, channel_message_id, binding_id,
    route_revision, task_id, outbound_kind
) VALUES (
    sqlc.arg('outbound_installation_id'), sqlc.arg('outbound_channel_type'),
    sqlc.arg('outbound_message_id'), sqlc.arg('outbound_binding_id'),
    sqlc.arg('outbound_route_revision'), sqlc.narg('outbound_task_id'),
    sqlc.arg('outbound_kind')
)
ON CONFLICT (installation_id, channel_message_id) DO NOTHING;

-- name: ListChannelOutboundMessagesByIDs :many
SELECT outbound.* FROM channel_outbound_message AS outbound
WHERE outbound.installation_id = @installation_id
  AND outbound.channel_message_id = ANY(@channel_message_ids::text[]);

-- =====================
-- channel_inbound_message_dedup
-- =====================

-- name: ClaimChannelInboundDedup :one
-- Two-phase idempotency gate with owner fencing. Returns the row when a
-- claim is acquired (fresh insert, or stale-reclaim of an in-flight claim
-- older than 60s); returns no rows when terminal (processed) or actively
-- in-flight. Every claim mints a fresh claim_token; Mark/Release are
-- fenced on it. See the table comment in migration 124 / the lark
-- predecessor for the full invariant set.
INSERT INTO channel_inbound_message_dedup (installation_id, message_id, claim_token)
VALUES ($1, $2, gen_random_uuid())
ON CONFLICT (installation_id, message_id) DO UPDATE
    SET received_at = now(),
        claim_token = gen_random_uuid()
    WHERE channel_inbound_message_dedup.processed_at IS NULL
      AND channel_inbound_message_dedup.received_at < now() - INTERVAL '60 seconds'
RETURNING installation_id, message_id, received_at, processed_at, claim_token;

-- name: MarkChannelInboundDedupProcessed :execrows
-- Locks a claim in as permanently processed after a durable outcome.
-- Invoked inside the chat_message tx (via qtx) on the ingest path so the
-- durable write and the Mark commit atomically. Token mismatch returns
-- zero rows (a reclaim happened); the caller rolls back its in-tx write.
UPDATE channel_inbound_message_dedup
SET processed_at = now()
WHERE installation_id = $1
  AND message_id = $2
  AND claim_token = $3
  AND processed_at IS NULL;

-- name: ReleaseChannelInboundDedup :execrows
-- Releases an in-flight claim when an infra error occurred before any
-- durable side effect, so a retry can re-acquire immediately. Fenced on
-- processed_at IS NULL and claim_token.
DELETE FROM channel_inbound_message_dedup
WHERE installation_id = $1
  AND message_id = $2
  AND claim_token = $3
  AND processed_at IS NULL;

-- name: ListChannelInboundDedupMessageIDs :many
-- Which of the given message ids already hold a dedup row: processed, or
-- claimed within the 60 seconds before ClaimChannelInboundDedup may reclaim
-- it. Telegram reads it before handing an album on, so a replayed album only
-- passes on the items not handed on before; a stale claim left by a crash
-- before its commit is not counted, so that item is handed on again.
SELECT message_id FROM channel_inbound_message_dedup
WHERE installation_id = @installation_id
  AND message_id = ANY(@message_ids::text[])
  AND (processed_at IS NOT NULL OR received_at >= now() - INTERVAL '60 seconds');

-- name: RecordChannelInboundDedupProcessed :exec
-- Records message ids as processed without a claim: the items of a Telegram
-- album that reached the engine as part of one message. Existing rows are
-- left as they are.
INSERT INTO channel_inbound_message_dedup (installation_id, message_id, processed_at)
SELECT @installation_id, unnest(@message_ids::text[]), now()
ON CONFLICT (installation_id, message_id) DO NOTHING;

-- name: PurgeChannelInboundDedup :exec
-- Vacuum job: remove dedup rows older than the supplied cutoff (e.g. 24h).
DELETE FROM channel_inbound_message_dedup
WHERE received_at < $1;

-- =====================
-- channel_inbound_audit
-- =====================

-- name: RecordChannelInboundDrop :exec
-- The only write path for dropped events. Deliberately carries no body
-- column — only routing / identity / drop_reason / timestamp.
INSERT INTO channel_inbound_audit (
    installation_id, channel_type, channel_chat_id, event_type,
    channel_event_id, channel_message_id, channel_sender_id, drop_reason, id
) VALUES (
    sqlc.narg('installation_id'),
    $1,
    sqlc.narg('channel_chat_id'),
    $2,
    sqlc.narg('channel_event_id'),
    sqlc.narg('channel_message_id'),
    sqlc.narg('channel_sender_id'),
    $3,
    COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
);

-- name: RecordChannelInboundAccepted :exec
-- The write path for an inbound event the pipeline admitted, which today is
-- only a sender let in by group open access. Same non-content shape as a drop
-- row: no body, drop_reason stays NULL, and actor_kind names the identity the
-- sender was admitted under.
INSERT INTO channel_inbound_audit (
    installation_id, channel_type, channel_chat_id, event_type,
    channel_event_id, channel_message_id, channel_sender_id, actor_kind, id
) VALUES (
    sqlc.narg('installation_id'),
    $1,
    sqlc.narg('channel_chat_id'),
    $2,
    sqlc.narg('channel_event_id'),
    sqlc.narg('channel_message_id'),
    sqlc.narg('channel_sender_id'),
    $3,
    COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
);

-- name: CreateChannelOutboundCardMessage :one
INSERT INTO channel_outbound_card_message (
    chat_session_id, task_id, channel_type, channel_chat_id,
    channel_card_message_id, status
) VALUES (
    $1, sqlc.narg('task_id'), $2, $3, $4, $5
)
RETURNING *;

-- name: GetChannelOutboundCardByTask :one
-- The partial unique index on (task_id) WHERE task_id IS NOT NULL
-- guarantees at most one row. Scoped by channel_type so a future non-Feishu
-- card for the same task is not patched as a Feishu card.
SELECT * FROM channel_outbound_card_message
WHERE task_id = sqlc.arg('task_id')
  AND channel_type = sqlc.arg('channel_type');

-- name: UpdateChannelOutboundCardStatus :exec
UPDATE channel_outbound_card_message
SET status = $2,
    last_patched_at = now()
WHERE id = $1;

-- name: DeleteChannelOutboundCardMessagesBySession :exec
-- Application-layer integrity (channel_* has no FK/cascade, MUL-3515 §4): drop the
-- outbound card-message rows for a chat_session being deleted. They are keyed by
-- chat_session_id with no FK and no reaper, so the standalone chat-session delete
-- path must prune them here alongside DeleteChannelChatSessionBindingBySession —
-- otherwise deleting a chat session leaves them as permanent orphans (Elon's
-- follow-up on #4810; the workspace/agent/reclaim sweeps already cover their
-- paths). A card that survived its session could only mis-route a later patch.
DELETE FROM channel_outbound_card_message
WHERE chat_session_id = $1;

-- =====================
-- channel_binding_token
-- =====================

-- name: CreateChannelBindingToken :one
-- Mints a single-use binding token for an unbound platform user. TTL cap
-- (15 min) enforced by the table CHECK in lockstep with
-- channel.BindingTokenTTL. Clamp against the database clock so small clock
-- skew between an app node and Postgres cannot reject an otherwise valid
-- 15-minute token. The HASH is stored, never the raw token.
INSERT INTO channel_binding_token (
    token_hash, workspace_id, installation_id, channel_type,
    channel_user_id, channel_user_name, expires_at
) VALUES (
    $1, $2, $3, $4, $5, sqlc.arg('channel_user_name'),
    LEAST(sqlc.arg('expires_at')::timestamptz, now() + INTERVAL '15 minutes')
)
RETURNING *;

-- name: FindLiveChannelBindingToken :one
-- Mint guard: the newest token for this platform user that is still
-- unconsumed, unexpired, and recent enough that the link already sitting in
-- their chat is the one to point back at. Without it every message from an
-- unbound user mints another row, so a user who keeps typing at a bot they
-- have not linked yet writes one row per message. This narrows that to
-- roughly one row per window; it is not a hard guarantee, since the caller
-- runs this and the insert as two statements.
--
-- `mint_interval` is the caller's throttle window (see
-- wecom.BindingTokenMintInterval). It is subtracted from now() rather than
-- passed in as an absolute cutoff so the whole window is measured on the
-- database clock: created_at is stamped by the column default, and comparing
-- it against an application-side timestamp would let clock skew between the
-- two stretch or shrink the window. The consumed_at / expires_at predicates
-- keep an already-redeemed or stale token from suppressing a mint the user
-- actually needs.
--
-- idx_channel_binding_token_installation covers the installation_id prefix;
-- the rest is a filter over that installation's live tokens, which is a small
-- set because nothing here outlives the 15-minute TTL.
SELECT * FROM channel_binding_token
WHERE installation_id = $1
  AND channel_type = $2
  AND channel_user_id = $3
  AND consumed_at IS NULL
  AND expires_at > now()
  AND created_at >= now() - sqlc.arg('mint_interval')::interval
ORDER BY created_at DESC
LIMIT 1;

-- name: PreviewChannelBindingToken :one
-- What a live link would bind, for the confirmation page. Read-only: the token
-- stays redeemable. The liveness predicates match ConsumeChannelBindingToken,
-- and channel_type keeps a link to the platform it was minted for.
SELECT
    t.workspace_id,
    t.installation_id,
    t.channel_user_id,
    t.channel_user_name,
    w.name AS workspace_name,
    a.name AS agent_name
FROM channel_binding_token t
JOIN workspace w ON w.id = t.workspace_id
JOIN channel_installation ci ON ci.id = t.installation_id
JOIN agent a ON a.id = ci.agent_id
WHERE t.token_hash = sqlc.arg('token_hash')
  AND t.channel_type = sqlc.arg('channel_type')
  AND t.consumed_at IS NULL
  AND t.expires_at > now();

-- name: ConsumeChannelBindingToken :one
-- Atomic redemption: returns the row only if the hash exists, is
-- unconsumed, and unexpired. Two simultaneous redemptions cannot both win.
UPDATE channel_binding_token
SET consumed_at = now()
WHERE token_hash = $1
  AND consumed_at IS NULL
  AND expires_at > now()
RETURNING *;

-- name: RecordChannelMediaPendingObject :one
-- Records upload intent BEFORE the PUT. A redelivered attempt refreshes the
-- settle window, but only while the row is still 'pending' — a key the
-- reconciler owns ('deleting') must never be resurrected — and only within
-- the SAME workspace: a cross-workspace key collision (impossible via the
-- derived key, but tenancy must never trust the key string) updates nothing
-- and returns no row, so the caller skips the upload entirely.
INSERT INTO channel_media_pending_object (
    storage_key, workspace_id, chat_message_id, storage_url, installation_id
)
VALUES ($1, $2, $3, $4, sqlc.narg(installation_id))
ON CONFLICT (storage_key) DO UPDATE
SET created_at = now(), next_attempt_at = now(),
    chat_message_id = EXCLUDED.chat_message_id,
    storage_url = EXCLUDED.storage_url
WHERE channel_media_pending_object.state = 'pending'
  AND channel_media_pending_object.workspace_id = EXCLUDED.workspace_id
RETURNING storage_key;

-- name: ClaimChannelMediaPendingObjectsForBind :many
-- Runs inside the attachment-insert transaction: commit landed ⇔ the intents
-- are gone, atomically, so an ambiguous COMMIT never needs adjudication. Only
-- 'pending' rows can be claimed — a key the reconciler moved to 'deleting'
-- is NOT returned, and the caller must skip attaching that object (the
-- placeholder stays; the reconciler will delete the object).
DELETE FROM channel_media_pending_object
WHERE storage_key = ANY(@storage_keys::text[])
  AND workspace_id = @workspace_id
  AND state = 'pending'
RETURNING storage_key;

-- name: ClaimNextChannelMediaPendingObjectForReconcile :one
-- Short-transaction claim of ONE due row, taken immediately before that row is
-- settled. Claiming a whole batch up front made the claim a promise the sweep
-- might not keep: a tail row sat in 'deleting' with attempt already bumped
-- while earlier rows ran, and could expire and be reclaimed before its own
-- DELETE was ever tried, inflating attempt/backoff for work that never
-- happened. One row per claim means attempt counts attempts.
-- MATERIALIZED pins the bounded candidate set so a nested-loop rescan cannot
-- move the LIMIT window to another row after an update.
--
-- Due means (a) 'pending' rows older than the settle delay — an operational
-- buffer only; correctness comes from the state flip, after which a bind can
-- never succeed on the key — or (b) 'deleting' rows whose lease expired (a
-- crashed or failed worker) — or (c) tombstones: the object was deleted, but a
-- PUT the client abandoned may still materialize it afterwards, so each due
-- tombstone gets another idempotent delete before the row is finally dropped.
-- FOR UPDATE SKIP LOCKED keeps replicas off each other's row; the
-- object-storage DELETE happens outside any transaction, gated by the lease
-- token. No row (ErrNoRows) means nothing is due — the sweep is done.
WITH due AS MATERIALIZED (
    SELECT cand.storage_key FROM channel_media_pending_object AS cand
    WHERE cand.next_attempt_at <= now()
      AND (
          (cand.state = 'pending' AND cand.created_at <= now() - @settle_delay::interval)
          OR (cand.state = 'deleting' AND (cand.lease_expires_at IS NULL OR cand.lease_expires_at <= now()))
          OR (cand.state = 'tombstoned' AND (cand.lease_expires_at IS NULL OR cand.lease_expires_at <= now()))
      )
    ORDER BY cand.next_attempt_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE channel_media_pending_object AS obj
SET state = CASE WHEN obj.state = 'tombstoned' THEN 'tombstoned' ELSE 'deleting' END,
    lease_token = @lease_token,
    lease_expires_at = now() + @lease::interval,
    attempt = obj.attempt + 1
FROM due
WHERE obj.storage_key = due.storage_key
RETURNING obj.*;

-- name: ReleaseChannelMediaPendingObject :exec
-- Object-storage DELETE failed: keep the row in 'deleting' (bind must still
-- never attach it), release the lease, and back off the next attempt.
-- workspace_id is redundant with the storage_key PK but explicit per the
-- tenancy rule: every query constrains the workspace column, never trusting
-- the key string.
UPDATE channel_media_pending_object
SET lease_token = NULL,
    lease_expires_at = NULL,
    next_attempt_at = now() + @backoff::interval,
    last_error = @last_error
WHERE storage_key = @storage_key
  AND workspace_id = @workspace_id
  AND lease_token = @lease_token;

-- name: TombstoneChannelMediaPendingObject :execrows
-- The object was deleted, but the row is KEPT as a tombstone: a PUT the client
-- abandoned before the delete may still materialize the object afterwards, and
-- no DELETE can be ordered against it. Each due tombstone re-runs the
-- reference check and, only if still unreferenced, triggers another idempotent
-- delete, so a late materialization is reclaimed by a later pass while an
-- object something durably reads is never removed;
-- only after the re-delete schedule is exhausted is the row dropped
-- (DeleteChannelMediaPendingObject). Lease-token guarded like every other
-- settle write; workspace_id explicit per the tenancy rule.
UPDATE channel_media_pending_object
SET state = 'tombstoned',
    lease_token = NULL,
    lease_expires_at = NULL,
    next_attempt_at = now() + @redelete_delay::interval,
    -- The pass index lives in its own column: a failed re-delete writes
    -- last_error, so carrying the schedule position there would reset the
    -- walk on every failure and a flaky store could keep the row alive
    -- indefinitely. The delete that got here succeeded, so any previous
    -- failure text is stale.
    tombstone_pass = @tombstone_pass,
    last_error = NULL
WHERE storage_key = @storage_key
  AND workspace_id = @workspace_id
  AND lease_token = @lease_token;

-- name: DeleteChannelMediaPendingObject :execrows
-- Drops a claimed row for good: a durable attachment reference was found, or
-- the tombstone's re-delete schedule is exhausted. Lease-token guarded so an
-- expired-lease reclaim by another
-- replica cannot be clobbered; workspace_id explicit per the tenancy rule.
DELETE FROM channel_media_pending_object
WHERE storage_key = @storage_key
  AND workspace_id = @workspace_id
  AND lease_token = @lease_token;

-- name: ChannelMediaObjectIsReferenced :one
-- The post-claim reference check: an attachment row carrying this object's
-- URL on the intended message. Only meaningful AFTER the claim flipped the
-- row to 'deleting' — from that point a bind can no longer succeed on the
-- key, so a negative answer is terminal, not a snapshot race. Re-run on every
-- tombstone pass as well: a positive answer there is an invariant violation,
-- and the object is kept and reported rather than deleted.
SELECT EXISTS (
    SELECT 1 FROM attachment
    WHERE chat_message_id = @chat_message_id
      AND workspace_id = @workspace_id
      AND url = @storage_url
) AS referenced;

-- ---------------------------------------------------------------------------
-- Reply delivery ownership (channel_reply_delivery).
--
-- One user turn, one owner, one reply. Every path that can put a message in a
-- chat proves it holds the turn's lease before it calls the provider, and
-- proves it still holds the lease when it records what happened.
-- ---------------------------------------------------------------------------

-- name: GetChannelReplyTurn :one
-- The root of a task's automatic-retry chain — the user turn all its attempts
-- belong to — and how far down the chain this attempt sits. A retry runs under
-- a new task id and must finish the reply its previous attempt started, so
-- ownership is keyed by the root; depth is what stops an earlier attempt's late
-- frame from taking the turn back off the retry that superseded it.
WITH RECURSIVE chain(task_id, parent_task_id, depth) AS (
    SELECT attempt.id, attempt.retry_of_task_id, 0
    FROM agent_task_queue attempt
    WHERE attempt.id = $1
    UNION ALL
    SELECT parent.id, parent.retry_of_task_id, chain.depth + 1
    FROM agent_task_queue parent
    JOIN chain ON parent.id = chain.parent_task_id
)
SELECT
    (SELECT root.task_id FROM chain root WHERE root.parent_task_id IS NULL LIMIT 1) AS turn_id,
    (SELECT COALESCE(MAX(step.depth), 0) FROM chain step)::int AS attempt_depth;

-- name: MoveChannelChat :execrows
-- The platform gave a conversation a new chat id (Telegram does when a group
-- becomes a supergroup). Its sessions and unfinished replies follow it. A
-- message id is only valid in the chat it was sent to, so an unfinished reply
-- lets go of the placeholder it was editing and is posted as a new message.
--
-- The binding stays where it is when the new chat already has one. A repeated
-- call finds nothing left under the old id and changes nothing.
WITH source AS (
    SELECT id FROM channel_chat_session_binding
    WHERE installation_id = @installation_id AND channel_chat_id = @old_chat_id::text
), deliveries AS (
    UPDATE channel_task_delivery
    SET channel_chat_id = @new_chat_id::text,
        config = jsonb_set(config, '{chat_id}', to_jsonb(@new_chat_id::text))
    WHERE binding_id IN (SELECT id FROM source) AND channel_chat_id = @old_chat_id::text
), replies AS (
    UPDATE channel_reply_delivery
    SET chat_id = @new_chat_id::text,
        send_state = CASE WHEN send_state = 'known' THEN 'none' ELSE send_state END,
        message_id = '',
        updated_at = now()
    WHERE binding_id IN (SELECT id FROM source) AND chat_id = @old_chat_id::text AND phase <> 'settled'
)
UPDATE channel_chat_session_binding AS binding
SET channel_chat_id = @new_chat_id::text,
    config = jsonb_set(binding.config, '{chat_id}', to_jsonb(@new_chat_id::text))
WHERE binding.id IN (SELECT id FROM source)
  AND NOT EXISTS (
      SELECT 1 FROM channel_chat_session_binding AS existing
      WHERE existing.installation_id = @installation_id AND existing.channel_chat_id = @new_chat_id::text
  );

-- name: AcquireChannelReplyDelivery :one
-- Take the turn's delivery lease, creating the row on first use. Returns no
-- row when the turn is settled, when a live owner holds it, or when a
-- streaming path asks for a reply the final answer has taken over — the three
-- cases where this caller must not touch the provider.
--
-- An expired lease is a process that died mid-delivery. Its successor gets the
-- turn, but never a clean slate: send_state survives, so an outstanding send
-- stays outstanding rather than being silently retried.
INSERT INTO channel_reply_delivery (
    turn_id, task_id, attempt_depth, binding_id, installation_id, channel_type, chat_id,
    phase, send_state, owner_token, owner_expires_at
) VALUES (
    @turn_id, @task_id, @attempt_depth, @binding_id, @installation_id, @channel_type, @chat_id,
    @phase, 'none', @owner_token, now() + make_interval(secs => @lease_seconds::double precision)
)
ON CONFLICT (turn_id) DO UPDATE
SET task_id = EXCLUDED.task_id,
    attempt_depth = EXCLUDED.attempt_depth,
    phase = CASE WHEN EXCLUDED.phase = 'terminal' THEN 'terminal' ELSE channel_reply_delivery.phase END,
    owner_token = EXCLUDED.owner_token,
    owner_expires_at = EXCLUDED.owner_expires_at,
    updated_at = now()
WHERE channel_reply_delivery.phase <> 'settled'
  AND (channel_reply_delivery.owner_token IS NULL OR channel_reply_delivery.owner_expires_at <= now())
  AND NOT (EXCLUDED.phase = 'streaming' AND channel_reply_delivery.phase = 'terminal')
  -- An attempt the retry chain has already moved past may not take the turn
  -- back: its late frames would rewrite what the user is reading with content
  -- from a run that was superseded.
  AND EXCLUDED.attempt_depth >= channel_reply_delivery.attempt_depth
RETURNING *;

-- name: GetChannelReplyDelivery :one
-- Read without taking the lease, so a caller that lost the race can tell
-- "someone else is working on it" from "this turn is finished".
SELECT * FROM channel_reply_delivery WHERE turn_id = $1;

-- name: ReleaseChannelReplyDelivery :execrows
-- Hand the turn back so the next path does not wait out the lease.
UPDATE channel_reply_delivery
SET owner_token = NULL, owner_expires_at = NULL, updated_at = now()
WHERE turn_id = $1 AND owner_token = $2;

-- name: RenewChannelReplyDelivery :execrows
-- Prove the turn is still ours and push the lease out. Terminal delivery holds
-- a turn across several scheduler rounds — edit pacing, a 429 backoff — so it
-- re-proves ownership before each Telegram call rather than trusting a lease
-- taken minutes earlier. No rows means another process took the turn over, and
-- this one must stop.
UPDATE channel_reply_delivery
SET owner_expires_at = now() + make_interval(secs => sqlc.arg(lease_seconds)::double precision), updated_at = now()
WHERE turn_id = sqlc.arg(turn_id) AND owner_token = sqlc.arg(owner_token) AND phase <> 'settled';

-- name: MarkChannelReplyDeliverySending :execrows
-- Publish a send before making it, so any other process reads "a send is
-- outstanding" rather than "nothing has been sent". A resolved earlier send
-- does not block the next part of a multi-part answer; an unresolved one does,
-- because that is the case where nobody knows what is already in the chat.
UPDATE channel_reply_delivery
SET send_state = 'in_flight', updated_at = now()
WHERE turn_id = $1 AND owner_token = $2 AND send_state NOT IN ('in_flight', 'unknown');

-- name: RecordChannelReplyDeliveryPlaceholder :execrows
-- The placeholder landed. It gives the turn an editable message; it delivers
-- no part of the final answer, so chunks_sent stays where it is.
UPDATE channel_reply_delivery
SET send_state = 'known', message_id = $3, updated_at = now()
WHERE turn_id = $1 AND owner_token = $2 AND send_state = 'in_flight';

-- name: RecordChannelReplyDeliveryChunk :execrows
-- A part of the final answer landed. message_id is only adopted when the turn
-- has no editable message yet, so later parts never retarget the first one.
UPDATE channel_reply_delivery
SET send_state = 'known',
    message_id = CASE WHEN message_id = '' THEN sqlc.arg(message_id)::text ELSE message_id END,
    chunks_sent = GREATEST(chunks_sent, sqlc.arg(chunks_sent)::int),
    updated_at = now()
WHERE turn_id = sqlc.arg(turn_id) AND owner_token = sqlc.arg(owner_token);

-- name: ResetChannelReplyDeliverySend :execrows
-- The provider answered and refused: nothing is in the chat, so the turn may
-- be attempted again.
UPDATE channel_reply_delivery
SET send_state = CASE WHEN message_id = '' THEN 'none' ELSE 'known' END, updated_at = now()
WHERE turn_id = $1 AND owner_token = $2 AND send_state = 'in_flight';

-- name: MarkChannelReplyDeliverySendUnknown :execrows
-- The response was lost. Recorded without the owner check: this is the write
-- that must survive a caller whose lease expired while its own request hung,
-- because the alternative is a successor assuming nothing was ever sent.
UPDATE channel_reply_delivery
SET send_state = 'unknown', updated_at = now()
WHERE turn_id = $1 AND send_state = 'in_flight';

-- name: SettleChannelReplyDelivery :execrows
-- Delivery is over. Nothing sends or edits for this turn afterwards.
UPDATE channel_reply_delivery
SET phase = 'settled', settled_reason = $3, owner_token = NULL, owner_expires_at = NULL, updated_at = now()
WHERE turn_id = $1 AND owner_token = $2 AND phase <> 'settled';

-- name: CloseChannelReplyDeliveryTurn :one
-- End a turn that has no answer to deliver — cancelled, or completed empty —
-- creating the row when the turn never reached the provider at all. Without
-- the insert, a first text frame arriving after the cancellation would find
-- nothing, open a placeholder, and leave it there forever.
INSERT INTO channel_reply_delivery (
    turn_id, task_id, attempt_depth, binding_id, installation_id, channel_type, chat_id,
    phase, send_state, settled_reason
) VALUES (
    @turn_id, @task_id, @attempt_depth, @binding_id, @installation_id, @channel_type, @chat_id,
    'settled', 'none', @settled_reason
)
ON CONFLICT (turn_id) DO UPDATE
SET phase = 'settled',
    settled_reason = @settled_reason,
    owner_token = NULL,
    owner_expires_at = NULL,
    updated_at = now()
WHERE channel_reply_delivery.phase <> 'settled'
  AND (channel_reply_delivery.owner_token IS NULL OR channel_reply_delivery.owner_expires_at <= now())
  -- Same one-way rule the claim follows. A cancellation or empty completion
  -- belonging to an attempt the retry chain has moved past must not end the
  -- turn: the attempt that superseded it is still delivering, and its answer
  -- would be dropped as "already settled".
  AND EXCLUDED.attempt_depth >= channel_reply_delivery.attempt_depth
RETURNING *;

-- name: IsChannelMessageTypingActive :one
-- Revalidate the exact input after a remote reaction Add. A pending debounce
-- input has no task yet; a sealed input follows its immutable owning task.
-- Do not use the binding's latest message or another turn's active task.
SELECT EXISTS (
    SELECT 1 FROM chat_message AS message
    JOIN chat_session AS session ON session.id = message.chat_session_id
    JOIN channel_chat_session_binding AS binding ON binding.chat_session_id = session.id
    JOIN channel_installation AS installation ON installation.id = binding.installation_id
    LEFT JOIN agent_task_queue AS task ON task.id = message.task_id
    LEFT JOIN agent AS task_agent ON task_agent.id = task.agent_id
    WHERE message.id = @message_id
      AND session.id = @chat_session_id
      AND session.workspace_id = @workspace_id
      AND installation.workspace_id = @workspace_id
      AND installation.id = @installation_id
      AND installation.channel_type = @channel_type
      AND binding.channel_type = @channel_type
      AND installation.status = 'active'
      AND session.status = 'active'
      AND binding.retired_at IS NULL
      AND message.role = 'user'
      AND message.channel_ingested
      AND NOT message.channel_typing_settled
      AND (message.task_id IS NULL OR (
          task_agent.workspace_id = @workspace_id
          AND task.chat_session_id = session.id
          AND task.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      ))
);
