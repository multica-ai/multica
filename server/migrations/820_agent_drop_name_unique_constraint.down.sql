-- Rollback 820: attach the table-wide unique index rebuilt concurrently by
-- 821 down as the original constraint (metadata only, no index build).
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
         WHERE conrelid = 'agent'::regclass
           AND conname = 'agent_workspace_name_unique'
    ) THEN
        ALTER TABLE agent
            ADD CONSTRAINT agent_workspace_name_unique
            UNIQUE USING INDEX agent_workspace_name_unique;
    END IF;
END;
$$;
