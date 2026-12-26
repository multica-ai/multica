-- MUL-11564: idx_agent_skill_agent is a leading prefix of the primary key
-- (agent_id, skill_id), which serves every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_skill_agent;
