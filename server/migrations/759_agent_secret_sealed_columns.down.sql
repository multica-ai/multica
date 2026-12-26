-- Dropping the sealed columns would destroy every encrypted value, so refuse
-- while any remain. Restore plaintext first with
-- `agent_secrets decrypt`, then roll back.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM agent
               WHERE custom_env_sealed IS NOT NULL
                  OR custom_args_sealed IS NOT NULL
                  OR mcp_config_sealed IS NOT NULL)
       OR EXISTS (SELECT 1 FROM workspace_mcp_server WHERE config_sealed IS NOT NULL) THEN
        RAISE EXCEPTION 'sealed agent secrets are still present; run `agent_secrets decrypt` before rolling back migration 759';
    END IF;
END
$$;

UPDATE workspace_mcp_server SET config = '{}'::jsonb WHERE config IS NULL;

ALTER TABLE workspace_mcp_server
    ALTER COLUMN config SET NOT NULL,
    DROP COLUMN IF EXISTS config_sealed;

ALTER TABLE agent
    DROP COLUMN IF EXISTS custom_env_sealed,
    DROP COLUMN IF EXISTS custom_args_sealed,
    DROP COLUMN IF EXISTS mcp_config_sealed;
