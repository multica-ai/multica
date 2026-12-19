-- MUL-11564: agent_invocation_target_agent_id_idx is a leading prefix of the
-- unique key (agent_id, target_type, target_id), which serves every lookup this
-- index served.
DROP INDEX CONCURRENTLY IF EXISTS agent_invocation_target_agent_id_idx;
