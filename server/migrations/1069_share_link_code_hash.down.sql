-- A sealed code cannot be turned back into plaintext here, so refuse while any
-- remain. Restore plaintext first with `agent_secrets decrypt`, then roll back.
-- Links the up migration deactivated or gave an expiry keep that state.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workspace_share_link WHERE code_sealed IS NOT NULL) THEN
        RAISE EXCEPTION 'sealed share link codes are still present; run `agent_secrets decrypt` before rolling back migration 1069';
    END IF;
END
$$;

ALTER TABLE workspace_share_link
    ALTER COLUMN code SET NOT NULL,
    DROP COLUMN IF EXISTS code_sealed,
    DROP COLUMN IF EXISTS code_hash;
