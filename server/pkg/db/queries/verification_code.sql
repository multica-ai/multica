-- name: CreateVerificationCode :one
INSERT INTO verification_code (email, code, code_hash, expires_at)
VALUES ($1, '', $2, $3)
RETURNING *;

-- name: InvalidateActiveVerificationCodes :exec
UPDATE verification_code
SET used = TRUE
WHERE email = $1
  AND used = FALSE;

-- name: GetLatestVerificationCode :one
SELECT * FROM verification_code
WHERE email = $1
  AND used = FALSE
  AND expires_at > now()
  AND attempts < 5
ORDER BY created_at DESC
LIMIT 1;

-- name: ConsumeVerificationCodeAttempt :one
UPDATE verification_code
SET attempts = attempts + 1
WHERE id = (
    SELECT vc.id FROM verification_code AS vc
    WHERE vc.email = $1
      AND vc.used = FALSE
      AND vc.expires_at > now()
    ORDER BY vc.created_at DESC
    LIMIT 1
)
  AND used = FALSE
  AND expires_at > now()
  AND attempts < 5
RETURNING *;

-- name: MarkVerificationCodeUsed :execrows
UPDATE verification_code
SET used = TRUE
WHERE id = $1
  AND used = FALSE;

-- name: GetLatestCodeByEmail :one
SELECT * FROM verification_code
WHERE email = $1
ORDER BY created_at DESC
LIMIT 1;

-- name: DeleteExpiredVerificationCodes :exec
DELETE FROM verification_code
WHERE expires_at < now() - interval '1 hour';

-- name: GetVerificationCodeLockout :one
SELECT * FROM verification_code_lockout
WHERE email = $1;

-- name: RecordVerificationCodeFailure :one
INSERT INTO verification_code_lockout (email, consecutive_failures, locked_until, updated_at)
VALUES (
    sqlc.arg(email),
    1,
    CASE WHEN 1 >= sqlc.arg(lockout_threshold)::integer THEN now() + make_interval(secs => sqlc.arg(lockout_seconds)::double precision) ELSE NULL END,
    now()
)
ON CONFLICT (email) DO UPDATE SET
    consecutive_failures = CASE
        WHEN verification_code_lockout.locked_until IS NOT NULL AND verification_code_lockout.locked_until <= now() THEN 1
        ELSE verification_code_lockout.consecutive_failures + 1
    END,
    locked_until = CASE
        WHEN (CASE
            WHEN verification_code_lockout.locked_until IS NOT NULL AND verification_code_lockout.locked_until <= now() THEN 1
            ELSE verification_code_lockout.consecutive_failures + 1
        END) >= sqlc.arg(lockout_threshold)::integer THEN now() + make_interval(secs => sqlc.arg(lockout_seconds)::double precision)
        ELSE NULL
    END,
    updated_at = now()
RETURNING *;

-- name: ResetVerificationCodeLockout :exec
DELETE FROM verification_code_lockout
WHERE email = $1;

-- name: DeleteExpiredVerificationCodeLockouts :exec
DELETE FROM verification_code_lockout
WHERE (locked_until IS NOT NULL AND locked_until < now() - interval '1 hour')
   OR (locked_until IS NULL AND updated_at < now() - interval '24 hours');
