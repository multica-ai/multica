-- name: LockUserRuntimePreference :exec
SELECT pg_advisory_xact_lock(
    hashtextextended(
        sqlc.arg('workspace_id')::uuid::text || ':' || sqlc.arg('user_id')::uuid::text || ':user_runtime_preference',
        0
    )
);

-- name: GetUserRuntimePreference :one
SELECT * FROM user_runtime_preference
WHERE workspace_id = $1 AND user_id = $2;

-- name: UpsertUserRuntimePreference :one
INSERT INTO user_runtime_preference (
    workspace_id,
    user_id,
    runtime_id,
    model,
    thinking_level,
    service_tier,
    max_concurrent_tasks,
    prioritize_over_recommended
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8
)
ON CONFLICT (workspace_id, user_id) DO UPDATE SET
    runtime_id = EXCLUDED.runtime_id,
    model = EXCLUDED.model,
    thinking_level = EXCLUDED.thinking_level,
    service_tier = EXCLUDED.service_tier,
    max_concurrent_tasks = EXCLUDED.max_concurrent_tasks,
    prioritize_over_recommended = EXCLUDED.prioritize_over_recommended,
    updated_at = now()
RETURNING *;

-- name: DeleteUserRuntimePreference :exec
DELETE FROM user_runtime_preference
WHERE workspace_id = $1 AND user_id = $2;

-- name: ClearUserRuntimePreferencesByRuntime :execrows
UPDATE user_runtime_preference
SET runtime_id = NULL,
    model = '',
    thinking_level = '',
    service_tier = '',
    updated_at = now()
WHERE runtime_id = $1;

-- name: UserHasRuntimePreferenceBinding :one
SELECT EXISTS (
    SELECT 1
    FROM user_runtime_preference
    WHERE workspace_id = $1
      AND user_id = $2
      AND runtime_id = $3
);
