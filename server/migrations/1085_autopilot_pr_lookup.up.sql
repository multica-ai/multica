CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_autopilot_run_pr_lookup
ON autopilot_run (autopilot_id, (trigger_payload ->> 'pullRequestKey'), created_at DESC, id DESC)
WHERE source = 'webhook' AND trigger_payload ->> 'pullRequestKey' IS NOT NULL;
