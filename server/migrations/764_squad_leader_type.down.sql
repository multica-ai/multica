-- Restores agent-only leadership. Adding the foreign key fails while any
-- squad still has a member leader; rotate those squads back to an agent
-- leader before rolling down.
ALTER TABLE squad DROP CONSTRAINT IF EXISTS squad_leader_type_check;
ALTER TABLE squad DROP COLUMN IF EXISTS leader_type;
ALTER TABLE squad ADD CONSTRAINT squad_leader_id_fkey
    FOREIGN KEY (leader_id) REFERENCES agent(id) ON DELETE RESTRICT;
