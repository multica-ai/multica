-- MUL-11564: idx_skill_file_skill is a leading prefix of the unique key
-- (skill_id, path), which serves every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_skill_file_skill;
