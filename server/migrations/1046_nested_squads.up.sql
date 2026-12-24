ALTER TABLE squad_member
    DROP CONSTRAINT IF EXISTS squad_member_member_type_check;

ALTER TABLE squad_member
    ADD CONSTRAINT squad_member_member_type_check
    CHECK (member_type IN ('agent', 'member', 'squad'));
