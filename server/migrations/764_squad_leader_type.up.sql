-- Squad leaders become polymorphic: 'agent' (existing behavior, dispatches
-- runs) or 'member' (a workspace member who dispatches work manually).
-- leader_id keeps holding the leader's UUID; its referent now depends on
-- leader_type, so the agent foreign key is dropped and leadership validity
-- (active workspace member, squad membership) is enforced in application
-- code, mirroring the no-foreign-key rule used by newer tables.
ALTER TABLE squad ADD COLUMN leader_type TEXT NOT NULL DEFAULT 'agent';
ALTER TABLE squad ADD CONSTRAINT squad_leader_type_check
    CHECK (leader_type IN ('agent', 'member'));

-- Drop whichever foreign key currently pins leader_id to agent(id). 084
-- created it inline, so the name is the Postgres default, but resolve it
-- dynamically so the migration does not depend on naming details.
DO $$
DECLARE
    con text;
BEGIN
    SELECT c.conname INTO con
      FROM pg_constraint c
      JOIN pg_attribute att ON att.attrelid = c.conrelid
       AND att.attname = 'leader_id'
       AND att.attnum = ANY(c.conkey)
     WHERE c.conrelid = 'squad'::regclass
       AND c.contype = 'f'
       AND c.confrelid = 'agent'::regclass
     LIMIT 1;
    IF con IS NOT NULL THEN
        EXECUTE format('ALTER TABLE squad DROP CONSTRAINT %I', con);
    END IF;
END $$;
