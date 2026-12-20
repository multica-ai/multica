-- ListAutopilots needs only the most recently triggered run per autopilot.
-- The created_at index serves run history pagination, but leaves this lookup
-- sorting all matching runs before LIMIT 1.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_autopilot_run_triggered_at
ON autopilot_run (autopilot_id, triggered_at DESC);
