-- Account deletion (MUL-10631) stops the account's Qoder connections inside the
-- deletion request and removes them in the cleanup job, matched by owner.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cloud_agent_connection_owner ON cloud_agent_connection (owner_id);
