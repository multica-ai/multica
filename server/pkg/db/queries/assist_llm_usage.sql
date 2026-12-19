-- name: InsertAssistLLMUsage :exec
INSERT INTO assist_llm_usage (
    workspace_id, purpose, chat_session_id, task_id, provider, model,
    input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
) VALUES (
    @workspace_id, @purpose, sqlc.narg(chat_session_id), sqlc.narg(task_id), @provider, @model,
    @input_tokens, @output_tokens, @cache_read_tokens, @cache_write_tokens
);

-- name: GetDashboardAssistUsageTotals :one
SELECT
    COUNT(*)::bigint AS calls,
    COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
    COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
    COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
    COALESCE(SUM(cache_write_tokens), 0)::bigint AS cache_write_tokens
FROM assist_llm_usage
WHERE workspace_id = sqlc.arg(workspace_id)::uuid
  AND created_at >= sqlc.arg(since)::timestamptz
  AND created_at < sqlc.arg(until)::timestamptz;

-- name: GetDashboardAssistUsageByPurpose :many
SELECT purpose,
       COUNT(*)::bigint AS calls,
       COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
       COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens
FROM assist_llm_usage
WHERE workspace_id = sqlc.arg(workspace_id)::uuid
  AND created_at >= sqlc.arg(since)::timestamptz
  AND created_at < sqlc.arg(until)::timestamptz
GROUP BY purpose
ORDER BY (COALESCE(SUM(input_tokens), 0) + COALESCE(SUM(output_tokens), 0)) DESC, purpose ASC;
