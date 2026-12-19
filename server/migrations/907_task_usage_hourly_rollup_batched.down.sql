-- Restore the unbatched rollup: 821's window function recomputes every dirty
-- hour in one statement, and 272's tick calls it once per window.

DROP FUNCTION IF EXISTS rollup_task_usage_hourly_drain();

CREATE OR REPLACE FUNCTION rollup_task_usage_hourly_window(
    p_from TIMESTAMPTZ,
    p_to   TIMESTAMPTZ
)
RETURNS BIGINT
LANGUAGE plpgsql
AS $$
DECLARE
    v_rows BIGINT;
BEGIN
    IF p_from >= p_to THEN
        RETURN 0;
    END IF;

    WITH
    dirty_hour_keys AS (
        SELECT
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
        UNION
        SELECT bucket_hour, workspace_id, runtime_id, agent_id,
               project_id, provider, model
          FROM task_usage_hourly_dirty
         WHERE enqueued_at < p_to
    ),
    dirty_hours AS (
        SELECT DISTINCT bucket_hour FROM dirty_hour_keys
    ),
    recomputed AS (
        SELECT dh.bucket_hour, r.*
          FROM dirty_hours dh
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

    DELETE FROM task_usage_hourly_dirty WHERE enqueued_at < p_to;

    RETURN v_rows;
END;
$$;

CREATE OR REPLACE FUNCTION rollup_task_usage_hourly()
RETURNS BIGINT
LANGUAGE plpgsql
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

        -- Cap each tick at a one-day window. In steady state v_from is
        -- recent, so LEAST picks `now() - 5 min` and nothing changes. But
        -- if the worker was paused (incident, migration freeze) the
        -- watermark can fall far behind; without the cap a single catch-up
        -- tick would recompute a multi-week window in one statement while
        -- holding lock 4246, blocking every other tick. Capped, catch-up
        -- advances in bounded one-day steps over successive ticks.
        v_to := LEAST(now() - INTERVAL '5 minutes', v_from + INTERVAL '1 day');

        IF v_from < v_to THEN
            v_rows := rollup_task_usage_hourly_window(v_from, v_to);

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

    -- TTL prune. Idempotent, and in steady state a no-op because each tick
    -- already drains the queue. It runs under the transaction-scoped lock —
    -- see the note at the top for what that costs after a long pause.
    PERFORM prune_task_usage_hourly_dirty();
    RETURN v_rows;
END;
$$;

DROP FUNCTION IF EXISTS rollup_task_usage_hourly_batch(TIMESTAMPTZ, TIMESTAMPTZ, INTEGER);
