-- Encrypted siblings for the agent configuration columns that carry
-- user-supplied credentials. See server/internal/agentsecret for the format.
--
-- When a *_sealed value is present it is authoritative and the plaintext
-- column holds an inert placeholder: '{}' for custom_env, '[]' for
-- custom_args, NULL for mcp_config and workspace_mcp_server.config. A binary
-- that predates these columns reads the placeholder, so it launches agents
-- without the secret rather than handing ciphertext to the runtime.
--
-- All additions are nullable without a default (metadata-only, no rewrite).
-- workspace_mcp_server.config loses NOT NULL so a sealed row can carry NULL
-- there: older binaries skip a NULL entry instead of mounting an empty server.
ALTER TABLE agent
    ADD COLUMN IF NOT EXISTS custom_env_sealed BYTEA,
    ADD COLUMN IF NOT EXISTS custom_args_sealed BYTEA,
    ADD COLUMN IF NOT EXISTS mcp_config_sealed BYTEA;

ALTER TABLE workspace_mcp_server
    ADD COLUMN IF NOT EXISTS config_sealed BYTEA,
    ALTER COLUMN config DROP NOT NULL;

COMMENT ON COLUMN agent.custom_env_sealed IS
    'AES-256-GCM sealed custom_env JSON (agentsecret v1). Authoritative when non-NULL; custom_env then holds ''{}''.';
COMMENT ON COLUMN agent.custom_args_sealed IS
    'AES-256-GCM sealed custom_args JSON (agentsecret v1). Authoritative when non-NULL; custom_args then holds ''[]''.';
COMMENT ON COLUMN agent.mcp_config_sealed IS
    'AES-256-GCM sealed mcp_config JSON (agentsecret v1). Authoritative when non-NULL; mcp_config then holds NULL.';
COMMENT ON COLUMN workspace_mcp_server.config_sealed IS
    'AES-256-GCM sealed config JSON (agentsecret v1). Authoritative when non-NULL; config then holds NULL.';
