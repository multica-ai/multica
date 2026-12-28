-- Recompute each dirty hour from that hour's task_usage rows instead of from
-- every task the dirty key's (runtime, agent) has ever run (MUL-11199).
--
-- 755 joined agent_task_queue on (runtime_id, agent_id) and only then kept
-- the usage rows whose hour matched, so a tick read the whole task history of
-- every agent it touched, however few usage rows actually changed. Its cost
-- grew with that history, not with the window.
--
-- Now every distinct dirty hour reads its own usage rows once, through
-- idx_task_usage_created_at, and keeps the rows that belong to a dirty key.
-- The hour bound sits in a LATERAL subquery so the planner sees it as a
-- parameter of one index range scan, not as a range join against the whole
-- table. task_usage_hour_bucket(created_at) = bucket_hour is the same
-- predicate as created_at in [bucket_hour, bucket_hour + 1 hour), because
-- every bucket_hour is produced by task_usage_hour_bucket.
--
-- The empty-bucket delete now finds its rows with EXCEPT (NULL-safe, hashed
-- or sorted) instead of a NOT EXISTS against the recomputed CTE. The planner
-- estimated that anti-join's outer side at one row and ran it as a nested
-- loop over the CTE, so its cost grew with the square of the dirty keys and
-- dominated any tick that covered more than an hour or two of catch-up.
-- Dirty keys, upsert and queue drain are unchanged.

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
