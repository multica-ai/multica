-- Queries for the agent_secrets maintenance command (cmd/agent_secrets),
-- which seals existing plaintext rows and, for a rollback, restores them.
-- Every write is conditional on the row still holding the value the command
-- read, so a concurrent API write is never overwritten: the row is skipped
-- and picked up by the next run. None of them touch updated_at.

-- name: ListAgentSecretBatch :many
SELECT id, workspace_id,
       custom_env, custom_args, mcp_config,
       custom_env_sealed, custom_args_sealed, mcp_config_sealed
FROM agent
WHERE id > @after_id
ORDER BY id
LIMIT @batch_size;

-- name: SealAgentCustomEnv :execrows
UPDATE agent SET custom_env = '{}'::jsonb, custom_env_sealed = @sealed::bytea
WHERE id = @id AND custom_env_sealed IS NULL AND custom_env = @expected::jsonb;

-- name: SealAgentCustomArgs :execrows
UPDATE agent SET custom_args = '[]'::jsonb, custom_args_sealed = @sealed::bytea
WHERE id = @id AND custom_args_sealed IS NULL AND custom_args = @expected::jsonb;

-- name: SealAgentMcpConfig :execrows
UPDATE agent SET mcp_config = NULL, mcp_config_sealed = @sealed::bytea
WHERE id = @id AND mcp_config_sealed IS NULL AND mcp_config = @expected::jsonb;

-- name: UnsealAgentCustomEnv :execrows
UPDATE agent SET custom_env = @plain::jsonb, custom_env_sealed = NULL
WHERE id = @id AND custom_env_sealed = @expected_sealed::bytea;

-- name: UnsealAgentCustomArgs :execrows
UPDATE agent SET custom_args = @plain::jsonb, custom_args_sealed = NULL
WHERE id = @id AND custom_args_sealed = @expected_sealed::bytea;

-- name: UnsealAgentMcpConfig :execrows
UPDATE agent SET mcp_config = @plain::jsonb, mcp_config_sealed = NULL
WHERE id = @id AND mcp_config_sealed = @expected_sealed::bytea;

-- name: ListWorkspaceMcpServerSecretBatch :many
SELECT id, workspace_id, config, config_sealed
FROM workspace_mcp_server
WHERE id > @after_id
ORDER BY id
LIMIT @batch_size;

-- name: SealWorkspaceMcpServerConfig :execrows
UPDATE workspace_mcp_server SET config = NULL, config_sealed = @sealed::bytea
WHERE id = @id AND config_sealed IS NULL AND config = @expected::jsonb;

-- name: UnsealWorkspaceMcpServerConfig :execrows
UPDATE workspace_mcp_server SET config = @plain::jsonb, config_sealed = NULL
WHERE id = @id AND config_sealed = @expected_sealed::bytea;

-- name: ListShareLinkCodeBatch :many
SELECT id, workspace_id, code, code_sealed
FROM workspace_share_link
WHERE id > @after_id
ORDER BY id
LIMIT @batch_size;

-- name: SealShareLinkCode :execrows
UPDATE workspace_share_link SET code = NULL, code_sealed = @sealed::bytea, code_hash = @code_hash::text
WHERE id = @id AND code_sealed IS NULL AND code = @expected::text;

-- name: UnsealShareLinkCode :execrows
UPDATE workspace_share_link SET code = @plain::text, code_sealed = NULL
WHERE id = @id AND code_sealed = @expected_sealed::bytea;

-- name: ResealShareLinkCode :execrows
UPDATE workspace_share_link SET code_sealed = @sealed::bytea
WHERE id = @id AND code_sealed = @expected_sealed::bytea;

-- name: CountAgentSecretStorage :one
-- Plaintext counts exclude the placeholders a sealed row leaves behind.
SELECT
    (SELECT COUNT(*) FROM agent WHERE custom_env_sealed IS NULL AND custom_env <> '{}'::jsonb)::bigint AS custom_env_plaintext,
    (SELECT COUNT(*) FROM agent WHERE custom_env_sealed IS NOT NULL)::bigint AS custom_env_sealed,
    (SELECT COUNT(*) FROM agent WHERE custom_args_sealed IS NULL AND custom_args <> '[]'::jsonb)::bigint AS custom_args_plaintext,
    (SELECT COUNT(*) FROM agent WHERE custom_args_sealed IS NOT NULL)::bigint AS custom_args_sealed,
    (SELECT COUNT(*) FROM agent WHERE mcp_config_sealed IS NULL AND mcp_config IS NOT NULL)::bigint AS mcp_config_plaintext,
    (SELECT COUNT(*) FROM agent WHERE mcp_config_sealed IS NOT NULL)::bigint AS mcp_config_sealed,
    (SELECT COUNT(*) FROM workspace_mcp_server WHERE config_sealed IS NULL AND config IS NOT NULL)::bigint AS workspace_mcp_plaintext,
    (SELECT COUNT(*) FROM workspace_mcp_server WHERE config_sealed IS NOT NULL)::bigint AS workspace_mcp_sealed,
    (SELECT COUNT(*) FROM workspace_share_link WHERE code_sealed IS NULL)::bigint AS share_link_code_plaintext,
    (SELECT COUNT(*) FROM workspace_share_link WHERE code_sealed IS NOT NULL)::bigint AS share_link_code_sealed,
    (SELECT COUNT(*) FROM squad_member WHERE custom_env_sealed IS NULL AND custom_env <> '{}'::jsonb)::bigint AS squad_member_env_plaintext,
    (SELECT COUNT(*) FROM squad_member WHERE custom_env_sealed IS NOT NULL)::bigint AS squad_member_env_sealed,
    (SELECT COUNT(*) FROM agent_task_queue
     WHERE status NOT IN ('completed', 'failed', 'cancelled')
       AND runtime_mcp_overlay IS NOT NULL
       AND jsonb_typeof(runtime_mcp_overlay) <> 'string')::bigint AS task_overlay_plaintext;

-- name: HasSealedAgentSecrets :one
-- Startup guard: a process without the data key must not run against a
-- database that already holds sealed values.
SELECT EXISTS (
    SELECT 1 FROM agent
    WHERE custom_env_sealed IS NOT NULL OR custom_args_sealed IS NOT NULL OR mcp_config_sealed IS NOT NULL
) OR EXISTS (
    SELECT 1 FROM workspace_mcp_server WHERE config_sealed IS NOT NULL
) OR EXISTS (
    SELECT 1 FROM workspace_share_link WHERE code_sealed IS NOT NULL
) OR EXISTS (
    SELECT 1 FROM squad_member WHERE custom_env_sealed IS NOT NULL
) AS present;

-- name: CountSealedAgentSecretsByKey :many
-- Sealed values per data key, for `agent_secrets status`. The key id is the
-- big-endian uint32 after the format byte of every sealed value.
SELECT key_id, COUNT(*)::bigint AS values
FROM (
    SELECT (get_byte(custom_env_sealed, 1)::bigint << 24 | get_byte(custom_env_sealed, 2) << 16
            | get_byte(custom_env_sealed, 3) << 8 | get_byte(custom_env_sealed, 4))::bigint AS key_id
    FROM agent WHERE length(custom_env_sealed) >= 5
    UNION ALL
    SELECT (get_byte(custom_args_sealed, 1)::bigint << 24 | get_byte(custom_args_sealed, 2) << 16
            | get_byte(custom_args_sealed, 3) << 8 | get_byte(custom_args_sealed, 4))::bigint
    FROM agent WHERE length(custom_args_sealed) >= 5
    UNION ALL
    SELECT (get_byte(mcp_config_sealed, 1)::bigint << 24 | get_byte(mcp_config_sealed, 2) << 16
            | get_byte(mcp_config_sealed, 3) << 8 | get_byte(mcp_config_sealed, 4))::bigint
    FROM agent WHERE length(mcp_config_sealed) >= 5
    UNION ALL
    SELECT (get_byte(config_sealed, 1)::bigint << 24 | get_byte(config_sealed, 2) << 16
            | get_byte(config_sealed, 3) << 8 | get_byte(config_sealed, 4))::bigint
    FROM workspace_mcp_server WHERE length(config_sealed) >= 5
    UNION ALL
    SELECT (get_byte(code_sealed, 1)::bigint << 24 | get_byte(code_sealed, 2) << 16
            | get_byte(code_sealed, 3) << 8 | get_byte(code_sealed, 4))::bigint
    FROM workspace_share_link WHERE length(code_sealed) >= 5
    UNION ALL
    SELECT (get_byte(custom_env_sealed, 1)::bigint << 24 | get_byte(custom_env_sealed, 2) << 16
            | get_byte(custom_env_sealed, 3) << 8 | get_byte(custom_env_sealed, 4))::bigint
    FROM squad_member WHERE length(custom_env_sealed) >= 5
    UNION ALL
    -- Task overlays are JSON strings "multica-sealed:v1:<unpadded base64>";
    -- the first 8 base64 characters decode to the format byte and key id.
    SELECT (get_byte(head, 1)::bigint << 24 | get_byte(head, 2) << 16
            | get_byte(head, 3) << 8 | get_byte(head, 4))::bigint
    FROM (
        SELECT decode(substring(runtime_mcp_overlay #>> '{}' FROM 19 FOR 8), 'base64') AS head
        FROM agent_task_queue
        WHERE runtime_mcp_overlay IS NOT NULL
          AND jsonb_typeof(runtime_mcp_overlay) = 'string'
          AND (runtime_mcp_overlay #>> '{}') LIKE 'multica-sealed:v1:%'
    ) overlay
) sealed
GROUP BY key_id
ORDER BY key_id;

-- name: ResealAgentCustomEnv :execrows
UPDATE agent SET custom_env_sealed = @sealed::bytea
WHERE id = @id AND custom_env_sealed = @expected_sealed::bytea;

-- name: ResealAgentCustomArgs :execrows
UPDATE agent SET custom_args_sealed = @sealed::bytea
WHERE id = @id AND custom_args_sealed = @expected_sealed::bytea;

-- name: ResealAgentMcpConfig :execrows
UPDATE agent SET mcp_config_sealed = @sealed::bytea
WHERE id = @id AND mcp_config_sealed = @expected_sealed::bytea;

-- name: ResealWorkspaceMcpServerConfig :execrows
UPDATE workspace_mcp_server SET config_sealed = @sealed::bytea
WHERE id = @id AND config_sealed = @expected_sealed::bytea;

-- name: ListTaskRuntimeMcpOverlays :many
-- Every task that still holds an overlay (it is cleared when the task reaches
-- a terminal state), with the workspace its overlay is sealed for. One pass:
-- the set is small, so no batching.
SELECT t.id, a.workspace_id, t.runtime_mcp_overlay
FROM agent_task_queue t
JOIN agent a ON a.id = t.agent_id
WHERE t.runtime_mcp_overlay IS NOT NULL
ORDER BY t.id;

-- name: ReplaceTaskRuntimeMcpOverlay :execrows
UPDATE agent_task_queue SET runtime_mcp_overlay = @overlay::jsonb
WHERE id = @id AND runtime_mcp_overlay = @expected::jsonb;

-- name: ListSquadMemberSecretBatch :many
-- Squad member env, with the workspace it is sealed for (the squad's).
SELECT sm.id, s.workspace_id, sm.custom_env, sm.custom_env_sealed
FROM squad_member sm
JOIN squad s ON s.id = sm.squad_id
WHERE sm.id > @after_id
ORDER BY sm.id
LIMIT @batch_size;

-- name: SealSquadMemberCustomEnv :execrows
UPDATE squad_member SET custom_env = '{}'::jsonb, custom_env_sealed = @sealed::bytea
WHERE id = @id AND custom_env_sealed IS NULL AND custom_env = @expected::jsonb;

-- name: UnsealSquadMemberCustomEnv :execrows
UPDATE squad_member SET custom_env = @plain::jsonb, custom_env_sealed = NULL
WHERE id = @id AND custom_env_sealed = @expected_sealed::bytea;

-- name: ResealSquadMemberCustomEnv :execrows
UPDATE squad_member SET custom_env_sealed = @sealed::bytea
WHERE id = @id AND custom_env_sealed = @expected_sealed::bytea;
