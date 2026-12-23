CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_account_deletion_due ON account_deletion (next_attempt_at) WHERE status = 'running';
