CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_feishu_results_due ON feishu_result_delivery (next_attempt_at, run_id) WHERE state IN ('pending','sending');
