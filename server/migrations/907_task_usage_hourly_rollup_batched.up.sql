-- Bound the hourly usage rollup to a fixed number of hours per transaction
-- (MUL-11591).
--
-- rollup_task_usage_hourly() recomputed, in one transaction, every hour its
-- window touched plus every hour anywhere in task_usage_hourly_dirty, and only
-- then advanced the watermark and drained the queue. Each distinct hour costs
-- one read of that hour's task_usage rows (821), so a tick had no upper bound:
-- the agent_task_queue and issue triggers re-dirty every hour a task or issue
-- ever had usage in (project move, issue delete, a task moved to another
-- runtime or squad), and those historical hours are mostly cold on disk. Such
-- a tick ran into the scheduler's 25-minute RunTimeout, rolled back, left the
-- watermark and the queue where they were, and the next tick started the same
-- work again, pinning the writer's xmin horizon the whole time.
--
-- rollup_task_usage_hourly_batch(p_from, p_to, p_max_hours) is 821's window
-- function with a cap on the hours it recomputes:
--   * Batch hours: the hours of the window's changed usage rows first, then
--     the hours of queue rows enqueued before p_to, newest first within each,
--     at most p_max_hours of them. Each one is recomputed exactly as in 821.
--   * Only the queue rows of the batch hours are deleted; the rest stay for a
--     later batch. Hours are never split: every key of a batch hour is
--     recomputed and drained together.
--   * Window keys outside the batch hours are put on the queue, so the
--     watermark still advances to p_to. They are enqueued just before p_to,
--     the new watermark, so the drain that follows the tick takes them in the
--     same scheduler run. Enqueuing them at now() would starve them: an hour
--     that stays active (a long-running task reports usage every 30 s) is
--     deferred again by every tick, and the conflict update would push its
--     row past the watermark each time. A row enqueued later by a trigger
--     keeps its newer enqueued_at. During a catch-up more than six days
--     behind, the value is held at now() - 6 days so the 7-day prune at the
--     end of the same tick cannot delete it.
--   * The queue delete now shares the recompute's statement and snapshot. 821
--     deleted in a second statement, whose newer snapshot could also remove
--     queue rows committed after the recompute had read the queue.
-- A NULL cap takes every hour: rollup_task_usage_hourly_window(p_from, p_to),
-- which the backfill tools and tests call, delegates that way and keeps its
-- behaviour.
--
-- rollup_task_usage_hourly() caps a tick at 6 hours, few enough that one
-- transaction stays short even when every hour is read cold. The new
-- rollup_task_usage_hourly_drain() works off the queue in 6-hour batches
-- without touching the window or watermark; the scheduler handler calls it,
-- each call its own transaction, until the queue has nothing left before the
-- watermark. A backlog therefore drains in short transactions that release
-- the xmin horizon between them, and a timeout loses one batch, not the tick.
-- Both take advisory lock 4246 exactly as before.
--
-- Both also run with jit = off. The recompute statement's estimated cost is
-- above the JIT thresholds, so every execution compiled it, which costs about
-- as much as recomputing a 6-hour batch; draining in batches would pay that
-- once per batch instead of once per tick. The uncapped window function keeps
-- the server's setting.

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
    queue_keys AS (
        SELECT DISTINCT bucket_hour, workspace_id, runtime_id, agent_id,
               project_id, provider, model
          FROM task_usage_hourly_dirty
         WHERE enqueued_at < p_to
    ),
    batch_hours AS (
        SELECT bucket_hour
          FROM (
                SELECT bucket_hour, 0 AS from_queue FROM window_keys
                UNION ALL
                SELECT bucket_hour, 1 AS from_queue FROM queue_keys
               ) h
         GROUP BY bucket_hour
         ORDER BY MIN(from_queue), bucket_hour DESC
         LIMIT p_max_hours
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

CREATE OR REPLACE FUNCTION rollup_task_usage_hourly_window(
    p_from TIMESTAMPTZ,
    p_to   TIMESTAMPTZ
)
RETURNS BIGINT
LANGUAGE plpgsql
AS $$
BEGIN
    IF p_from >= p_to THEN
        RETURN 0;
    END IF;
    RETURN rollup_task_usage_hourly_batch(p_from, p_to, NULL);
END;
$$;

-- 272's tick, with the window recompute capped at 6 hours.
CREATE OR REPLACE FUNCTION rollup_task_usage_hourly()
RETURNS BIGINT
LANGUAGE plpgsql
SET jit = off
AS $$
DECLARE
    v_lock_ok BOOLEAN;
    v_from    TIMESTAMPTZ;
    v_to      TIMESTAMPTZ;
    v_rows    BIGINT := 0;
BEGIN
    SELECT pg_try_advisory_xact_lock(4246) INTO v_lock_ok;
    IF NOT v_lock_ok THEN
        RETURN 0;
    END IF;

    BEGIN
        UPDATE task_usage_hourly_rollup_state
           SET last_run_started_at = now(),
               last_error          = NULL
         WHERE id = 1
        RETURNING watermark_at INTO v_from;

        -- Cap each tick at a one-day window (see 272). The hours the window
        -- finds beyond the batch cap are queued, not dropped.
        v_to := LEAST(now() - INTERVAL '5 minutes', v_from + INTERVAL '1 day');

        IF v_from < v_to THEN
            v_rows := rollup_task_usage_hourly_batch(v_from, v_to, 6);

            UPDATE task_usage_hourly_rollup_state
               SET watermark_at         = v_to,
                   last_run_finished_at = now(),
                   last_run_rows        = v_rows
             WHERE id = 1;
        ELSE
            UPDATE task_usage_hourly_rollup_state
               SET last_run_finished_at = now(),
                   last_run_rows        = 0
             WHERE id = 1;
        END IF;
    EXCEPTION WHEN OTHERS THEN
        UPDATE task_usage_hourly_rollup_state
           SET last_error           = SQLERRM,
               last_run_finished_at = now()
         WHERE id = 1;
        RAISE;
    END;

    PERFORM prune_task_usage_hourly_dirty();
    RETURN v_rows;
END;
$$;

-- One queue-only batch: recompute up to 6 hours of the queue rows enqueued
-- before the watermark and delete them. The window and the watermark are left
-- to rollup_task_usage_hourly(). Returns NULL when there is nothing to drain or
-- another caller holds 4246, so a caller looping on it knows to stop.
CREATE OR REPLACE FUNCTION rollup_task_usage_hourly_drain()
RETURNS BIGINT
LANGUAGE plpgsql
SET jit = off
AS $$
DECLARE
    v_watermark TIMESTAMPTZ;
BEGIN
    IF NOT pg_try_advisory_xact_lock(4246) THEN
        RETURN NULL;
    END IF;

    SELECT watermark_at INTO v_watermark
      FROM task_usage_hourly_rollup_state
     WHERE id = 1;

    IF NOT EXISTS (
        SELECT 1 FROM task_usage_hourly_dirty WHERE enqueued_at < v_watermark
    ) THEN
        RETURN NULL;
    END IF;

    -- An empty window (p_from = p_to): only queue rows enqueued before the
    -- watermark are recomputed.
    RETURN rollup_task_usage_hourly_batch(v_watermark, v_watermark, 6);
END;
$$;
