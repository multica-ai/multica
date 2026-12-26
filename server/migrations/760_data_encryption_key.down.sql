-- Dropping the keys makes every sealed value unreadable, so refuse while any
-- remain. Restore plaintext first with `agent_secrets decrypt`.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM agent
               WHERE custom_env_sealed IS NOT NULL
                  OR custom_args_sealed IS NOT NULL
                  OR mcp_config_sealed IS NOT NULL)
       OR EXISTS (SELECT 1 FROM workspace_mcp_server WHERE config_sealed IS NOT NULL) THEN
        RAISE EXCEPTION 'sealed agent secrets are still present; run `agent_secrets decrypt` before rolling back migration 760';
    END IF;
END
$$;

DROP TABLE IF EXISTS data_encryption_key;
DROP FUNCTION IF EXISTS data_encryption_key_append_only();
