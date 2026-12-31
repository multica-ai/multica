-- Look up only the agents a rollup batch needs (MUL-12741).
--
-- rollup_task_usage_hourly_batch joins agent twice, to find the workspace of
-- the window's agents and of the dirty agents. plpgsql can run the statement
-- with a generic plan, which does not know how narrow the window or how small
-- the batch is. It then estimates enough rows to read every agent through
-- idx_agent_workspace_id_keyset for each join, so a batch with a few dirty
-- agents still costs more as the platform gains agents.
--
-- Both joins now start from the distinct agents and reach each one through
-- agent_pkey. OFFSET 0 keeps the lookup from being turned back into a join the
-- planner may satisfy with a full scan. The window resolves its keys first, and
-- MATERIALIZED keeps the lookup apart from them, so a long window looks up each
-- agent once and not once per usage row.
--
-- agent.id is unique, so the workspace of a key does not depend on when it is
-- looked up, and the keys are the same. Everything else is 1083's, and the
-- signature is unchanged.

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
    window_usage_keys AS (
        SELECT DISTINCT
            task_usage_hour_bucket(tu.created_at) AS bucket_hour,
            atq.runtime_id                        AS runtime_id,
            atq.agent_id                          AS agent_id,
            i.project_id                          AS project_id,
            tu.provider                           AS provider,
            tu.model                              AS model
          FROM task_usage tu
          JOIN agent_task_queue atq ON atq.id = tu.task_id
          LEFT JOIN issue       i   ON i.id   = atq.issue_id
         WHERE atq.runtime_id IS NOT NULL
           AND (
                (tu.updated_at >= p_from AND tu.updated_at < p_to)
                OR (tu.updated_at IS NULL
                    AND tu.created_at >= p_from
                    AND tu.created_at <  p_to)
           )
    ),
    -- One agent lookup per agent in the window, not per usage row or key.
    window_agents AS MATERIALIZED (
        SELECT d.agent_id, a.workspace_id
          FROM (SELECT DISTINCT agent_id FROM window_usage_keys) d
         CROSS JOIN LATERAL (
            SELECT agent.workspace_id
              FROM agent
             WHERE agent.id = d.agent_id
            OFFSET 0
         ) a
    ),
    window_keys AS (
        SELECT k.bucket_hour, wa.workspace_id, k.runtime_id, k.agent_id,
               k.project_id, k.provider, k.model
          FROM window_usage_keys k
          JOIN window_agents wa ON wa.agent_id = k.agent_id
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
    dirty_agents AS MATERIALIZED (
        SELECT d.agent_id, a.workspace_id
          FROM (SELECT DISTINCT agent_id FROM dirty_hour_keys) d
         CROSS JOIN LATERAL (
            SELECT agent.workspace_id
              FROM agent
             WHERE agent.id = d.agent_id
            OFFSET 0
         ) a
    ),
    -- The batch hours' usage rows that belong to a dirty agent's task. Each
    -- side of the join is read once per batch: the hours through
    -- idx_task_usage_created_at, the tasks through the (agent_id, id) index
    -- alone.
    dirty_agent_usage AS MATERIALIZED (
        SELECT hu.*, dt.workspace_id
          FROM (
                SELECT dh.bucket_hour, u.*
                  FROM batch_hours dh
                 CROSS JOIN LATERAL (
                    SELECT tu.task_id, tu.provider, tu.model,
                           tu.input_tokens, tu.output_tokens,
                           tu.cache_read_tokens, tu.cache_write_tokens,
                           tu.cost_usd_ticks
                      FROM task_usage tu
                     WHERE tu.created_at >= dh.bucket_hour
                       AND tu.created_at <  dh.bucket_hour + INTERVAL '1 hour'
                    OFFSET 0
                 ) u
                OFFSET 0
               ) hu
          JOIN (
                SELECT t.id AS task_id, da.workspace_id
                  FROM dirty_agents da
                 CROSS JOIN LATERAL (
                    SELECT atq.id
                      FROM agent_task_queue atq
                     WHERE atq.agent_id = da.agent_id
                    OFFSET 0
                 ) t
                OFFSET 0
               ) dt ON dt.task_id = hu.task_id
    ),
    recomputed AS (
        SELECT
            tu.bucket_hour,
            tu.workspace_id,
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
          FROM dirty_agent_usage tu
         CROSS JOIN LATERAL (
            SELECT q.runtime_id, q.agent_id, q.issue_id, q.usage_squad_id, q.squad_id
              FROM agent_task_queue q
             WHERE q.id = tu.task_id
            OFFSET 0
         ) atq
          LEFT JOIN issue i ON i.id = atq.issue_id
         WHERE EXISTS (
               SELECT 1
                 FROM dirty_hour_keys hk
                WHERE hk.bucket_hour  = tu.bucket_hour
                  AND hk.workspace_id = tu.workspace_id
                  AND hk.runtime_id   = atq.runtime_id
                  AND hk.agent_id     = atq.agent_id
                  AND hk.project_id IS NOT DISTINCT FROM i.project_id
                  AND hk.provider     = tu.provider
                  AND hk.model        = tu.model
         )
         GROUP BY 1, 2, 3, 4, 5, 6, 7, 8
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
