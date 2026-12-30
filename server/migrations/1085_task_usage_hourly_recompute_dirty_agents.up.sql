-- Recompute a rollup batch from the usage of its dirty agents only
-- (MUL-12666).
--
-- 957's recompute read every usage row of the batch's hours, looked up the
-- task, agent and issue of each one, and only then dropped the rows whose key
-- was not dirty. A batch usually has a few dirty keys per hour, so nearly all
-- of those lookups, each a random read of agent_task_queue, were for rows it
-- threw away, and their number grew with the whole platform's usage.
--
-- The dirty keys already name their agents, so the recompute now
--   1. lists the tasks of the dirty agents from idx_agent_task_queue_agent_id_keyset
--      (agent_id, id), without reading the task rows,
--   2. keeps the hours' usage rows that belong to one of those tasks, and
--   3. looks up the task and issue of only those rows.
-- The EXISTS filter on the full key is unchanged. It already required the
-- agent and its workspace to match a dirty key, so step 2 drops only rows it
-- would have dropped, and the rollup rows are the same.
--
-- 755 also started from the dirty agents, and 821 moved away from it because
-- it read the task rows and usage of each agent's whole history. Step 1 still
-- grows with that history, but reads only index entries, once per batch.
--
-- plpgsql plans this statement with little idea of how many rows an hour or a
-- queue batch holds, and the overestimate is enough to choose a full scan of
-- agent or agent_task_queue. The OFFSET 0 subqueries and MATERIALIZED keep the
-- steps in this order, each reached through its index.
--
-- Only the recompute changes: batch hours, dirty keys, deferral, queue drain,
-- upsert and empty-row delete are 957's. The signature is the same, so the
-- callers (tick, drain, window) need no change.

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
    dirty_agents AS MATERIALIZED (
        SELECT d.agent_id, a.workspace_id
          FROM (SELECT DISTINCT agent_id FROM dirty_hour_keys) d
          JOIN agent a ON a.id = d.agent_id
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
