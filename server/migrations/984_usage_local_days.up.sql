-- Read only the part of a UTC hour visible in the requested range.
-- Keep this lookup separate so each invocation has one indexed created_at
-- range. Joining a timestamp series directly to the facts can instead scan
-- the full task history. A task has one usage row per provider and model.
CREATE FUNCTION usage_hour_slice(p_start timestamptz, p_end timestamptz,
                                 p_workspace uuid, p_runtime uuid)
RETURNS SETOF task_usage_hourly
LANGUAGE plpgsql STABLE AS $$
BEGIN
    -- RETURN QUERY matches task_usage_hourly by position. Keep this list in
    -- sync with its column order and types when migrating the rollup table.
    RETURN QUERY
    SELECT tu.created_at, a.workspace_id, q.runtime_id, q.agent_id, i.project_id,
           tu.provider, tu.model, tu.input_tokens, tu.output_tokens,
           tu.cache_read_tokens, tu.cache_write_tokens, 1::bigint, 1::bigint,
           COALESCE(tu.updated_at, tu.created_at), COALESCE(tu.cost_usd_ticks, 0),
           CASE WHEN tu.cost_usd_ticks IS NULL THEN tu.input_tokens ELSE 0 END,
           CASE WHEN tu.cost_usd_ticks IS NULL THEN tu.output_tokens ELSE 0 END,
           CASE WHEN tu.cost_usd_ticks IS NULL THEN tu.cache_read_tokens ELSE 0 END,
           CASE WHEN tu.cost_usd_ticks IS NULL THEN tu.cache_write_tokens ELSE 0 END,
           COALESCE(q.usage_squad_id, q.squad_id)
    FROM task_usage tu
    JOIN agent_task_queue q ON q.id = tu.task_id
    JOIN agent a ON a.id = q.agent_id
    LEFT JOIN issue i ON i.id = q.issue_id
    WHERE tu.created_at >= p_start
      AND tu.created_at < p_end
      AND q.runtime_id IS NOT NULL
      AND (a.workspace_id = p_workspace OR q.runtime_id = p_runtime);
END;
$$;

-- A UTC hour can straddle the viewer's midnight. Replace just those
-- hours with their source rows, using the event timestamp as the bucket
-- for the caller's date projection. A NULL zone requests totals only,
-- so only the lower bound can split an hour.
CREATE FUNCTION usage_calendar_rows(p_since timestamptz, p_zone text, p_workspace uuid, p_runtime uuid)
RETURNS SETOF task_usage_hourly
LANGUAGE sql STABLE AS $$
    WITH boundaries AS (
        SELECT p_since AS instant
        UNION ALL
        -- Enumerate civil dates: the offset can change within the window.
        SELECT midnight AT TIME ZONE p_zone
        FROM generate_series(
            date_trunc('day', p_since AT TIME ZONE p_zone) + interval '1 day',
            date_trunc('day', now() AT TIME ZONE p_zone),
            interval '1 day'
        ) AS days(midnight)
    ),
    split_hours AS (
        SELECT DISTINCT task_usage_hour_bucket(instant) AS hour_start
        FROM boundaries
        WHERE instant <> task_usage_hour_bucket(instant)
    )
    SELECT h.*
    FROM task_usage_hourly h
    WHERE (h.workspace_id = p_workspace OR h.runtime_id = p_runtime)
      AND h.bucket_hour >= p_since
      AND NOT EXISTS (SELECT FROM split_hours s WHERE s.hour_start = h.bucket_hour)
    UNION ALL
    SELECT part.*
    FROM split_hours s
    CROSS JOIN LATERAL usage_hour_slice(
        GREATEST(s.hour_start, p_since), s.hour_start + interval '1 hour',
        p_workspace, p_runtime
    ) AS part
$$;
