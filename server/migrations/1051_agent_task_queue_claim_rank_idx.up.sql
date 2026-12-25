-- Backs ClaimAgentTask and ListClaimCandidateAgents, which take one agent's
-- queued runs in this order: one priority level is worth one hour of waiting.
-- AT TIME ZONE 'UTC' makes the expression immutable, which an index requires.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_claim_rank
    ON agent_task_queue (
        runtime_id,
        agent_id,
        ((COALESCE(fire_at, created_at) AT TIME ZONE 'UTC') - priority * interval '1 hour'),
        id
    )
    WHERE status = 'queued';
