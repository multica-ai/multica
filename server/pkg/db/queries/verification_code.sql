-- Every code carries a purpose ('login', 'account_deletion' or 'two_factor'). Each query
-- below is scoped to one purpose, so a code is only ever redeemed, invalidated
-- or rate-limited within the flow it was sent for.

-- name: CreateVerificationCode :one
INSERT INTO verification_code (email, code, code_hash, expires_at, purpose)
VALUES (@email, '', @code_hash, @expires_at, @purpose)
RETURNING *;

-- name: InvalidateActiveVerificationCodes :exec
UPDATE verification_code
SET used = TRUE
WHERE email = @email
  AND purpose = @purpose
  AND used = FALSE;

-- name: GetLatestVerificationCode :one
SELECT * FROM verification_code
WHERE email = @email
  AND purpose = @purpose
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
    WHERE vc.email = @email
      AND vc.purpose = @purpose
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

-- name: ClaimVerificationCodeSend :execrows
-- Claims the right to email one code to an address for one purpose. 0 rows
-- means the next code is not due yet. Either way the row stays locked until the
-- caller's transaction ends.
--
-- daily_limit codes go out min_interval_seconds apart within 24 hours of the
-- first one. After that they are slow_interval_seconds apart until the 24 hours
-- are over.
INSERT INTO verification_code_send AS s (email, purpose, window_started_at, sent_count, next_send_at)
VALUES (
    @email, @purpose, now(), 1,
    now() + make_interval(secs => sqlc.arg(min_interval_seconds)::double precision)
)
ON CONFLICT (email, purpose) DO UPDATE SET
    window_started_at = CASE
        WHEN s.window_started_at <= now() - interval '24 hours' THEN now()
        ELSE s.window_started_at
    END,
    sent_count = CASE
        WHEN s.window_started_at <= now() - interval '24 hours' THEN 1
        ELSE s.sent_count + 1
    END,
    next_send_at = now() + make_interval(secs => CASE
        WHEN s.window_started_at > now() - interval '24 hours'
            AND s.sent_count + 1 >= sqlc.arg(daily_limit)::integer
            THEN sqlc.arg(slow_interval_seconds)::double precision
        ELSE sqlc.arg(min_interval_seconds)::double precision
    END)
WHERE s.next_send_at <= now();

-- name: GetVerificationCodeSend :one
SELECT * FROM verification_code_send
WHERE email = @email
  AND purpose = @purpose;

-- name: DeleteVerificationCodeSend :exec
DELETE FROM verification_code_send
WHERE email = @email
  AND purpose = @purpose;

-- name: DeleteVerificationCodeSendsByEmail :exec
-- Every purpose: used when the account behind the email is deleted.
DELETE FROM verification_code_send
WHERE email = $1;

-- name: DeleteStaleVerificationCodeSends :execrows
-- Deletes one bounded batch of rows that no longer limit anything, oldest
-- window first. Run by the scheduler, never by a request: it looks across
-- every address. idx_verification_code_send_window_started_at finds the
-- windows that are over, and the rows found are deleted by ctid, so neither
-- step reads the rows still in use. A row a request holds is left for the next
-- batch.
DELETE FROM verification_code_send AS s
WHERE s.ctid = ANY(ARRAY(
    SELECT stale.ctid
    FROM verification_code_send AS stale
    WHERE stale.window_started_at <= now() - interval '24 hours'
      AND stale.next_send_at <= now()
    ORDER BY stale.window_started_at
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE SKIP LOCKED
));

-- name: DeleteVerificationCodesByEmail :exec
-- Every purpose: used when the account behind the email is deleted.
DELETE FROM verification_code
WHERE email = $1;

-- name: DeleteExpiredVerificationCodes :execrows
DELETE FROM verification_code
WHERE expires_at < now() - interval '1 hour';

-- name: GetVerificationCodeLockout :one
SELECT * FROM verification_code_lockout
WHERE email = $1;

-- name: RecordVerificationCodeFailure :one
-- Counts one more failure for the address. The count starts over at 1 once a
-- lock has ended, and once failures that never led to a lock are 24 hours old.
-- It decides that from the row itself, so the result is the same whether or not
-- DeleteExpiredVerificationCodeLockouts has removed the old row yet.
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
        WHEN verification_code_lockout.locked_until IS NULL AND verification_code_lockout.updated_at < now() - interval '24 hours' THEN 1
        ELSE verification_code_lockout.consecutive_failures + 1
    END,
    locked_until = CASE
        WHEN (CASE
            WHEN verification_code_lockout.locked_until IS NOT NULL AND verification_code_lockout.locked_until <= now() THEN 1
            WHEN verification_code_lockout.locked_until IS NULL AND verification_code_lockout.updated_at < now() - interval '24 hours' THEN 1
            ELSE verification_code_lockout.consecutive_failures + 1
        END) >= sqlc.arg(lockout_threshold)::integer THEN now() + make_interval(secs => sqlc.arg(lockout_seconds)::double precision)
        ELSE NULL
    END,
    updated_at = now()
RETURNING *;

-- name: ResetVerificationCodeLockout :exec
DELETE FROM verification_code_lockout
WHERE email = $1;

-- name: DeleteExpiredVerificationCodeLockouts :execrows
DELETE FROM verification_code_lockout
WHERE (locked_until IS NOT NULL AND locked_until < now() - interval '1 hour')
   OR (locked_until IS NULL AND updated_at < now() - interval '24 hours');
