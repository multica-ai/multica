-- Give the longest-waiting queued hours a fixed share of every rollup batch
-- (MUL-11714).
--
-- 907 picks a batch's hours as "the window's hours first, then the queue's,
-- newest first within each", and both the tick and the drain use that order.
-- When every scheduler run's budget is spent on newer hours (hours that stay
-- active are re-dirtied in every window, and the tick queues the ones it has
-- no room for), the older queued hours never reach a batch and their rollup
-- stays at its old value however long they wait.
--
-- Each batch now fills (p_max_hours + 1) / 2 of its hours, 3 of 6, with the
-- queued hours that have waited longest, then fills the rest in 907's order.
-- Every hour that has waited longer than a given queued hour holds one of
-- those slots in each batch, and an hour that starts waiting later cannot pass
-- it, so every queued hour reaches a batch within a bounded number of batches
-- however much new work keeps arriving. The tick's own batch takes its share
-- too, so a run whose tick uses the whole drain budget still moves the oldest
-- hours. The other half keeps the newest hours current, which is what the
-- usage dashboards mostly read.
--
-- How long an hour has waited cannot be read from enqueued_at: every re-dirty
-- (the GREATEST(...) in each trigger's conflict update) and every deferral by
-- the tick moves it later, and the queue delete relies on it as the time of
-- the latest change so that it never drops a notification committed after the
-- recompute read the queue. first_enqueued_at keeps the time the row was
-- inserted instead: inserts take the column default, and no conflict update
-- assigns it. A row the batch drains is deleted, so the hour's next
-- notification starts a new wait.
--
-- When the queue empties every run nothing changes: the same hours are
-- recomputed, only in a different order across the run's batches. A NULL cap
-- (rollup_task_usage_hourly_window) still takes every hour.
--
-- ADD COLUMN with a non-volatile default only updates the catalog, so existing
-- rows read the migration time without a table rewrite. It still takes ACCESS
-- EXCLUSIVE on the queue, which the triggers on task_usage, agent_task_queue
-- and issue write to. Fail fast rather than queue those writes behind a
-- long-running rollup transaction, the same as 825 and 906; the migration
-- retries on the next run.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE task_usage_hourly_dirty
    ADD COLUMN IF NOT EXISTS first_enqueued_at TIMESTAMPTZ NOT NULL DEFAULT now();

COMMENT ON COLUMN task_usage_hourly_dirty.first_enqueued_at IS
    'When the row was inserted. Unlike enqueued_at, a later re-dirty of the same key does not move it. Rollup batches order queued hours by it so the longest-waiting hours keep getting recomputed.';

CREATE OR REPLACE FUNCTION rollup_task_usage_hourly_batch(
    p_from      TIMESTAMPTZ,
    p_to        TIMESTAMPTZ,
    p_max_hours INTEGER
)
RETURNS BIGINT
LANGUAGE plpgsql
AS $$
DECLARE
    v_rows BIGINT;
BEGIN
    WITH
    window_keys AS (
        SELECT DISTINCT
            task_usage_hour_bucket(tu.created_at) AS bucket_hour,
            a.workspace_id                        AS workspace_id,
            atq.runtime_id                        AS runtime_id,
            atq.agent_id                          AS agent_id,
            i.project_id                          AS project_id,
            tu.provider                           AS provider,
            tu.model                              AS model
          FROM task_usage tu
          JOIN agent_task_queue atq ON atq.id      = tu.task_id
          JOIN agent            a   ON a.id        = atq.agent_id
          LEFT JOIN issue       i   ON i.id        = atq.issue_id
         WHERE atq.runtime_id IS NOT NULL
           AND (
                (tu.updated_at >= p_from AND tu.updated_at < p_to)
                OR (tu.updated_at IS NULL
                    AND tu.created_at >= p_from
                    AND tu.created_at <  p_to)
           )
    ),
    queue_rows AS (
        SELECT bucket_hour, workspace_id, runtime_id, agent_id,
               project_id, provider, model, first_enqueued_at
          FROM task_usage_hourly_dirty
         WHERE enqueued_at < p_to
    ),
    queue_keys AS (
        SELECT DISTINCT bucket_hour, workspace_id, runtime_id, agent_id,
               project_id, provider, model
          FROM queue_rows
    ),
    -- waiting_since is NULL for an hour only the window found.
    candidate_hours AS (
        SELECT bucket_hour,
               MIN(from_queue)    AS from_queue,
               MIN(waiting_since) AS waiting_since
          FROM (
                SELECT bucket_hour, 0 AS from_queue, NULL::timestamptz AS waiting_since
                  FROM window_keys
                UNION ALL
                SELECT bucket_hour, 1 AS from_queue, first_enqueued_at
                  FROM queue_rows
               ) h
         GROUP BY bucket_hour
    ),
    longest_waiting AS (
        SELECT bucket_hour
          FROM candidate_hours
         WHERE waiting_since IS NOT NULL
         ORDER BY waiting_since, bucket_hour
         LIMIT (p_max_hours + 1) / 2
    ),
    batch_hours AS (
        SELECT bucket_hour FROM longest_waiting
        UNION ALL
        (SELECT bucket_hour
           FROM candidate_hours
          WHERE bucket_hour NOT IN (SELECT bucket_hour FROM longest_waiting)
          ORDER BY from_queue, bucket_hour DESC
          LIMIT p_max_hours - (SELECT COUNT(*) FROM longest_waiting))
    ),
    dirty_hour_keys AS (
        SELECT * FROM window_keys
         WHERE bucket_hour IN (SELECT bucket_hour FROM batch_hours)
        UNION
        SELECT * FROM queue_keys
         WHERE bucket_hour IN (SELECT bucket_hour FROM batch_hours)
    ),
    deferred AS (
        INSERT INTO task_usage_hourly_dirty (
            bucket_hour, workspace_id, runtime_id, agent_id,
            project_id, provider, model, enqueued_at
        )
        SELECT bucket_hour, workspace_id, runtime_id, agent_id,
               project_id, provider, model,
               GREATEST(p_to - INTERVAL '1 microsecond', now() - INTERVAL '6 days')
          FROM window_keys
         WHERE bucket_hour NOT IN (SELECT bucket_hour FROM batch_hours)
        ON CONFLICT (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model) DO UPDATE
            SET enqueued_at = GREATEST(task_usage_hourly_dirty.enqueued_at, EXCLUDED.enqueued_at)
    ),
    drained AS (
        DELETE FROM task_usage_hourly_dirty
         WHERE enqueued_at < p_to
           AND bucket_hour IN (SELECT bucket_hour FROM batch_hours)
    ),
    recomputed AS (
        SELECT dh.bucket_hour, r.*
          FROM batch_hours dh
         CROSS JOIN LATERAL (
            SELECT
                a.workspace_id,
                atq.runtime_id,
                atq.agent_id,
                i.project_id,
                COALESCE(atq.usage_squad_id, atq.squad_id) AS squad_id,
                tu.provider,
                tu.model,
                SUM(tu.input_tokens)::bigint       AS input_tokens,
                SUM(tu.output_tokens)::bigint      AS output_tokens,
                SUM(tu.cache_read_tokens)::bigint  AS cache_read_tokens,
                SUM(tu.cache_write_tokens)::bigint AS cache_write_tokens,
                COALESCE(SUM(tu.cost_usd_ticks), 0)::bigint AS cost_usd_ticks,
                COALESCE(SUM(tu.input_tokens)       FILTER (WHERE tu.cost_usd_ticks IS NULL), 0)::bigint AS uncosted_input_tokens,
                COALESCE(SUM(tu.output_tokens)      FILTER (WHERE tu.cost_usd_ticks IS NULL), 0)::bigint AS uncosted_output_tokens,
                COALESCE(SUM(tu.cache_read_tokens)  FILTER (WHERE tu.cost_usd_ticks IS NULL), 0)::bigint AS uncosted_cache_read_tokens,
                COALESCE(SUM(tu.cache_write_tokens) FILTER (WHERE tu.cost_usd_ticks IS NULL), 0)::bigint AS uncosted_cache_write_tokens,
                COUNT(DISTINCT tu.task_id)::bigint AS task_count,
                COUNT(*)::bigint                   AS event_count
              FROM task_usage       tu
              JOIN agent_task_queue atq ON atq.id = tu.task_id
              JOIN agent            a   ON a.id   = atq.agent_id
              LEFT JOIN issue       i   ON i.id   = atq.issue_id
             WHERE tu.created_at >= dh.bucket_hour
               AND tu.created_at <  dh.bucket_hour + INTERVAL '1 hour'
               AND EXISTS (
                   SELECT 1
                     FROM dirty_hour_keys hk
                    WHERE hk.bucket_hour  = dh.bucket_hour
                      AND hk.workspace_id = a.workspace_id
                      AND hk.runtime_id   = atq.runtime_id
                      AND hk.agent_id     = atq.agent_id
                      AND hk.project_id IS NOT DISTINCT FROM i.project_id
                      AND hk.provider     = tu.provider
                      AND hk.model        = tu.model
               )
             GROUP BY 1, 2, 3, 4, 5, 6, 7
         ) r
    ),
    upserted AS (
        INSERT INTO task_usage_hourly AS d (
            bucket_hour, workspace_id, runtime_id, agent_id,
            project_id, squad_id, provider, model,
            input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
            cost_usd_ticks,
            uncosted_input_tokens, uncosted_output_tokens,
            uncosted_cache_read_tokens, uncosted_cache_write_tokens,
            task_count, event_count
        )
        SELECT
            bucket_hour, workspace_id, runtime_id, agent_id,
            project_id, squad_id, provider, model,
            input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
            cost_usd_ticks,
            uncosted_input_tokens, uncosted_output_tokens,
            uncosted_cache_read_tokens, uncosted_cache_write_tokens,
            task_count, event_count
          FROM recomputed
        ON CONFLICT (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model) DO UPDATE
            SET input_tokens                = EXCLUDED.input_tokens,
                output_tokens               = EXCLUDED.output_tokens,
                cache_read_tokens           = EXCLUDED.cache_read_tokens,
                cache_write_tokens          = EXCLUDED.cache_write_tokens,
                cost_usd_ticks              = EXCLUDED.cost_usd_ticks,
                uncosted_input_tokens       = EXCLUDED.uncosted_input_tokens,
                uncosted_output_tokens      = EXCLUDED.uncosted_output_tokens,
                uncosted_cache_read_tokens  = EXCLUDED.uncosted_cache_read_tokens,
                uncosted_cache_write_tokens = EXCLUDED.uncosted_cache_write_tokens,
                task_count                  = EXCLUDED.task_count,
                event_count                 = EXCLUDED.event_count,
                updated_at                  = now()
        RETURNING 1
    ),
    emptied AS (
        SELECT d.bucket_hour, d.workspace_id, d.runtime_id, d.agent_id,
               d.project_id, d.squad_id, d.provider, d.model
          FROM task_usage_hourly d
          JOIN dirty_hour_keys hk
            ON d.bucket_hour  = hk.bucket_hour
           AND d.workspace_id = hk.workspace_id
           AND d.runtime_id   = hk.runtime_id
           AND d.agent_id     = hk.agent_id
           AND d.project_id IS NOT DISTINCT FROM hk.project_id
           AND d.provider     = hk.provider
           AND d.model        = hk.model
        EXCEPT
        SELECT bucket_hour, workspace_id, runtime_id, agent_id,
               project_id, squad_id, provider, model
          FROM recomputed
    ),
    deleted_empty AS (
        DELETE FROM task_usage_hourly d
         USING emptied e
         WHERE d.bucket_hour  = e.bucket_hour
           AND d.workspace_id = e.workspace_id
           AND d.runtime_id   = e.runtime_id
           AND d.agent_id     = e.agent_id
           AND d.project_id IS NOT DISTINCT FROM e.project_id
           AND d.squad_id   IS NOT DISTINCT FROM e.squad_id
           AND d.provider     = e.provider
           AND d.model        = e.model
        RETURNING 1
    )
    SELECT (SELECT COUNT(*) FROM upserted) + (SELECT COUNT(*) FROM deleted_empty)
      INTO v_rows;

    RETURN v_rows;
END;
$$;
