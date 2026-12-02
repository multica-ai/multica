-- Per-email lockout for password sign-in. Mirrors verification_code_lockout:
-- consecutive failures are counted across requests, and the row locks the
-- email for a fixed duration once the threshold is crossed. The two tables are
-- separate so each sign-in method has its own failure budget.

-- name: GetPasswordLoginLockout :one
SELECT * FROM password_login_lockout
WHERE email = $1;

-- name: RecordPasswordLoginFailure :one
INSERT INTO password_login_lockout (email, consecutive_failures, locked_until, updated_at)
VALUES (
    sqlc.arg(email),
    1,
    CASE WHEN 1 >= sqlc.arg(lockout_threshold)::integer THEN now() + make_interval(secs => sqlc.arg(lockout_seconds)::double precision) ELSE NULL END,
    now()
)
ON CONFLICT (email) DO UPDATE SET
    consecutive_failures = CASE
        WHEN password_login_lockout.locked_until IS NOT NULL AND password_login_lockout.locked_until <= now() THEN 1
        ELSE password_login_lockout.consecutive_failures + 1
    END,
    locked_until = CASE
        WHEN (CASE
            WHEN password_login_lockout.locked_until IS NOT NULL AND password_login_lockout.locked_until <= now() THEN 1
            ELSE password_login_lockout.consecutive_failures + 1
        END) >= sqlc.arg(lockout_threshold)::integer THEN now() + make_interval(secs => sqlc.arg(lockout_seconds)::double precision)
        ELSE NULL
    END,
    updated_at = now()
RETURNING *;

-- name: ResetPasswordLoginLockout :exec
DELETE FROM password_login_lockout
WHERE email = $1;

-- name: DeleteExpiredPasswordLoginLockouts :exec
DELETE FROM password_login_lockout
WHERE (locked_until IS NOT NULL AND locked_until < now() - interval '1 hour')
   OR (locked_until IS NULL AND updated_at < now() - interval '24 hours');
