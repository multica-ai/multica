-- name: DeleteTaskToolReads :exec
DELETE FROM task_tool_read WHERE task_id = $1;

-- name: InsertTaskToolRead :exec
INSERT INTO task_tool_read (
    task_id, workspace_id, issue_id, command, args_digest, result_bytes, truncated, duration_ms
) VALUES (
    @task_id, @workspace_id, sqlc.narg(issue_id), @command, @args_digest, @result_bytes, @truncated, @duration_ms
);

-- name: ListTaskToolReads :many
SELECT id, task_id, command, args_digest, result_bytes, truncated, duration_ms, created_at
FROM task_tool_read
WHERE task_id = $1
ORDER BY id;

-- name: GetDashboardContextTotals :one
-- Workspace-level context source bytes and token totals for one time window
-- (token attribution dashboard). Receipt JSON is metadata only.
SELECT
    COUNT(DISTINCT t.id)::bigint AS task_count,
    COALESCE(SUM(tu.input_tokens), 0)::bigint AS input_tokens,
    COALESCE(SUM(tu.output_tokens), 0)::bigint AS output_tokens,
    COALESCE(SUM(tu.cache_read_tokens), 0)::bigint AS cache_read_tokens,
    COALESCE(SUM(tu.cache_write_tokens), 0)::bigint AS cache_write_tokens,
    COALESCE(SUM(COALESCE((r.receipt->>'brief_bytes')::bigint, 0)), 0)::bigint AS brief_bytes,
    COALESCE(SUM(COALESCE((r.receipt->>'prompt_bytes')::bigint, 0)), 0)::bigint AS prompt_bytes,
    COALESCE(SUM(COALESCE((
        SELECT SUM((s->>'bytes')::bigint)
        FROM jsonb_array_elements(COALESCE(r.receipt->'sources', '[]'::jsonb)) s
        WHERE s->>'kind' = 'skill'
    ), 0)), 0)::bigint AS skill_bytes,
    COALESCE(SUM(COALESCE((r.receipt->>'mcp_schema_bytes')::bigint, 0)), 0)::bigint AS mcp_schema_bytes
FROM agent_task_queue t
JOIN agent a ON a.id = t.agent_id
LEFT JOIN task_context_receipt r ON r.task_id = t.id
LEFT JOIN (
    SELECT task_id,
           SUM(input_tokens) AS input_tokens,
           SUM(output_tokens) AS output_tokens,
           SUM(cache_read_tokens) AS cache_read_tokens,
           SUM(cache_write_tokens) AS cache_write_tokens
    FROM task_usage
    GROUP BY task_id
) tu ON tu.task_id = t.id
WHERE a.workspace_id = sqlc.arg(ws_id)::uuid
  AND t.created_at >= sqlc.arg(since)::timestamptz
  AND t.created_at < sqlc.arg(until)::timestamptz;

-- name: GetDashboardToolReadBytesTotals :one
SELECT
    COUNT(*)::bigint AS calls,
    COALESCE(SUM(tr.result_bytes), 0)::bigint AS result_bytes,
    COUNT(*) FILTER (WHERE tr.truncated)::bigint AS truncated_calls,
    COALESCE(SUM(tr.duration_ms), 0)::bigint AS duration_ms
FROM task_tool_read tr
JOIN agent_task_queue t ON t.id = tr.task_id
WHERE tr.workspace_id = sqlc.arg(ws_id)::uuid
  AND t.created_at >= sqlc.arg(since)::timestamptz
  AND t.created_at < sqlc.arg(until)::timestamptz;

-- name: GetDashboardToolReadByCommand :many
SELECT tr.command,
       COUNT(*)::bigint AS calls,
       COALESCE(SUM(tr.result_bytes), 0)::bigint AS result_bytes,
       COUNT(*) FILTER (WHERE tr.truncated)::bigint AS truncated_calls,
       COALESCE(SUM(tr.duration_ms), 0)::bigint AS duration_ms
FROM task_tool_read tr
JOIN agent_task_queue t ON t.id = tr.task_id
WHERE tr.workspace_id = sqlc.arg(ws_id)::uuid
  AND t.created_at >= sqlc.arg(since)::timestamptz
  AND t.created_at < sqlc.arg(until)::timestamptz
GROUP BY tr.command
ORDER BY result_bytes DESC, tr.command ASC;

-- name: GetDashboardToolReadRepeatStats :one
-- Same-argument repeated reads within one task: total_reads vs calls beyond
-- the first identical request (a proxy for re-reading unchanged context).
WITH per_task AS (
    SELECT tr.task_id, tr.args_digest, COUNT(*) AS n
    FROM task_tool_read tr
    JOIN agent_task_queue t ON t.id = tr.task_id
    WHERE tr.workspace_id = sqlc.arg(ws_id)::uuid
      AND t.created_at >= sqlc.arg(since)::timestamptz
      AND t.created_at < sqlc.arg(until)::timestamptz
    GROUP BY tr.task_id, tr.args_digest
)
SELECT COALESCE(SUM(n), 0)::bigint AS total_reads,
       COALESCE(SUM(GREATEST(n - 1, 0)), 0)::bigint AS repeat_reads
FROM per_task;

-- name: GetDashboardTaskInputTokensP99 :one
SELECT COALESCE(percentile_cont(0.99) WITHIN GROUP (ORDER BY per_task.tokens), 0)::bigint AS input_tokens_p99
FROM (
    SELECT SUM(tu.input_tokens) AS tokens
    FROM agent_task_queue t
    JOIN agent a ON a.id = t.agent_id
    JOIN task_usage tu ON tu.task_id = t.id
    WHERE a.workspace_id = sqlc.arg(ws_id)::uuid
      AND t.created_at >= sqlc.arg(since)::timestamptz
      AND t.created_at < sqlc.arg(until)::timestamptz
    GROUP BY t.id
) per_task;
