-- MUL-11360: ListTaskUsageByIDs and ListIssueTaskUsage look usage rows up by
-- task_id, read the same nine columns, and order by (task_id, model). With
-- only task_id indexed, every matching row was fetched from the heap, where
-- the runs of one agent or issue sit on scattered pages. This index carries
-- every column the two queries read, so both become index-only scans, and its
-- key order matches their ORDER BY, so the sort step goes away. Keep the
-- INCLUDE list in step with those queries' select lists.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_usage_task_covering
    ON task_usage (task_id, model)
    INCLUDE (provider, input_tokens, output_tokens, cache_read_tokens,
             cache_write_tokens, cost_usd_ticks, credits_micros);
