-- MUL-11564: idx_squad_member_squad is a leading prefix of the unique key
-- (squad_id, member_type, member_id), which serves every lookup this index
-- served.
DROP INDEX CONCURRENTLY IF EXISTS idx_squad_member_squad;
