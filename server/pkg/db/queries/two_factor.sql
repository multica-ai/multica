-- Two-step verification (MUL-11964). See
-- server/internal/handler/two_factor.go for the flows.

-- name: GetUserTwoFactor :one
SELECT * FROM user_two_factor
WHERE user_id = $1;

-- name: CreateUserTwoFactor :exec
INSERT INTO user_two_factor (user_id)
VALUES ($1)
ON CONFLICT (user_id) DO NOTHING;

-- name: DeleteUserTwoFactor :execrows
DELETE FROM user_two_factor
WHERE user_id = $1;

-- name: RecordSecondFactorFailure :exec
-- Counts one failed second-factor attempt and locks the account's second
-- factor once the count reaches the threshold. A lock that has already run
-- out starts the count again from one, like RecordVerificationCodeFailure.
UPDATE user_two_factor
SET consecutive_failures = CASE
        WHEN locked_until IS NOT NULL AND locked_until <= now() THEN 1
        ELSE consecutive_failures + 1
    END,
    locked_until = CASE
        WHEN (CASE
            WHEN locked_until IS NOT NULL AND locked_until <= now() THEN 1
            ELSE consecutive_failures + 1
        END) >= sqlc.arg(lockout_threshold)::integer THEN now() + make_interval(secs => sqlc.arg(lockout_seconds)::double precision)
        ELSE NULL
    END,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id);

-- name: ResetSecondFactorFailures :exec
UPDATE user_two_factor
SET consecutive_failures = 0,
    locked_until = NULL,
    updated_at = now()
WHERE user_id = $1
  AND (consecutive_failures <> 0 OR locked_until IS NOT NULL);

-- name: GetUserTOTP :one
SELECT * FROM user_totp
WHERE user_id = $1;

-- name: UpsertPendingUserTOTP :execrows
-- Starts (or restarts) authenticator setup. Changes nothing (0 rows) when a
-- confirmed secret exists: that one is only removed by turning two-step
-- verification off.
INSERT INTO user_totp (user_id, secret_sealed)
VALUES (sqlc.arg(user_id), sqlc.arg(secret_sealed))
ON CONFLICT (user_id) DO UPDATE
SET secret_sealed = EXCLUDED.secret_sealed,
    last_used_step = 0,
    created_at = now()
WHERE user_totp.confirmed_at IS NULL;

-- name: ConfirmUserTOTP :execrows
-- Confirms the setup whose code was just checked. Matching secret_sealed makes
-- it a no-op when setup was restarted in between, so the stored secret is
-- always the one the person's authenticator holds.
UPDATE user_totp
SET confirmed_at = now(),
    last_used_step = sqlc.arg(step)
WHERE user_id = sqlc.arg(user_id)
  AND confirmed_at IS NULL
  AND secret_sealed = sqlc.arg(secret_sealed);

-- name: AdvanceUserTOTPStep :execrows
-- Accepts a code for step only when no code for that step or a later one was
-- accepted before, so each code works once even under concurrent requests.
UPDATE user_totp
SET last_used_step = sqlc.arg(step)
WHERE user_id = sqlc.arg(user_id)
  AND confirmed_at IS NOT NULL
  AND last_used_step < sqlc.arg(step);

-- name: DeleteUserTOTP :exec
DELETE FROM user_totp
WHERE user_id = $1;

-- name: CreateUserRecoveryCodes :exec
INSERT INTO user_recovery_code (user_id, code_hash)
SELECT sqlc.arg(user_id), unnest(sqlc.arg(code_hashes)::text[]);

-- name: RedeemUserRecoveryCode :execrows
UPDATE user_recovery_code
SET used_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND code_hash = sqlc.arg(code_hash)
  AND used_at IS NULL;

-- name: CountUnusedUserRecoveryCodes :one
SELECT count(*) FROM user_recovery_code
WHERE user_id = $1
  AND used_at IS NULL;

-- name: DeleteUserRecoveryCodes :exec
DELETE FROM user_recovery_code
WHERE user_id = $1;

-- name: CreateLoginChallenge :exec
INSERT INTO auth_login_challenge (token_hash, user_id, first_factor, expires_at)
VALUES (
    sqlc.arg(token_hash),
    sqlc.arg(user_id),
    sqlc.arg(first_factor),
    now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision)
);

-- name: ConsumeLoginChallengeAttempt :one
-- Claims one attempt on a live pending sign-in before the second factor is
-- checked, so concurrent requests cannot exceed the attempt ceiling.
UPDATE auth_login_challenge
SET attempts = attempts + 1
WHERE token_hash = sqlc.arg(token_hash)
  AND consumed_at IS NULL
  AND expires_at > now()
  AND attempts < sqlc.arg(max_attempts)::integer
RETURNING *;

-- name: CompleteLoginChallenge :execrows
-- Single use: only the request that flips consumed_at gets a session.
UPDATE auth_login_challenge
SET consumed_at = now()
WHERE token_hash = $1
  AND consumed_at IS NULL
  AND expires_at > now();

-- name: DeleteExpiredLoginChallenges :exec
DELETE FROM auth_login_challenge
WHERE expires_at < now() - interval '1 hour';

-- name: DeleteLoginChallengesByUser :exec
DELETE FROM auth_login_challenge
WHERE user_id = $1;
