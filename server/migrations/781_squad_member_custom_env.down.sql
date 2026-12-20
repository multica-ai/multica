-- Dropping the columns would destroy every stored value, so refuse while any
-- member still has one. Clear them first (save an empty map on each member),
-- then roll back.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM squad_member
               WHERE custom_env_sealed IS NOT NULL OR custom_env <> '{}'::jsonb) THEN
        RAISE EXCEPTION 'squad member environment variables are still present; clear them before rolling back migration 781';
    END IF;
END
$$;

ALTER TABLE squad_member
    DROP COLUMN IF EXISTS custom_env_sealed,
    DROP COLUMN IF EXISTS custom_env;
