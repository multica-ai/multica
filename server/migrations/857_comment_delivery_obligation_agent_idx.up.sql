-- Agent cancellation clears pending comment inputs by agent. comment_id comes
-- second so a claim that probes through this index still seeks one exact key.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_comment_delivery_obligation_agent
    ON comment_delivery_obligation (agent_id, comment_id);
