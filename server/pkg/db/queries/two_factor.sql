-- Two-step verification (MUL-11964). See
-- server/internal/handler/two_factor.go for the flows.

-- name: GetUserTwoFactor :one
SELECT * FROM user_two_factor
WHERE user_id = $1;

-- name: CreateUserTwoFactor :execrows
-- Turns two-step verification on. Changes nothing (0 rows) when it is already
-- on, which is how the caller tells the first method from one added later.
INSERT INTO user_two_factor (user_id)
VALUES ($1)
ON CONFLICT (user_id) DO NOTHING;

-- name: LockUserTwoFactor :exec
-- Serializes changes to what an account can pass the second step with:
-- adding or removing a method, replacing the recovery codes, turning it off.
-- Each takes this first and holds it to the end of its transaction, so two
-- removals cannot each see the other's method as the one that remains and
-- two replacements cannot each leave a set of recovery codes.
--
-- An advisory lock, not the account's user_two_factor row: that row does not
-- exist while two-step verification is off, and the first method being added
-- has to queue behind a removal like any other change.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg('user_id')::uuid::text || ':two_factor', 0));

-- name: DeleteUserTwoFactor :execrows
DELETE FROM user_two_factor
WHERE user_id = $1;

-- name: RecordSecondFactorFailure :exec
-- Counts one failed second-factor attempt and locks the account's second
-- factor once the count reaches the threshold. A lock that has already run
-- out starts the count again from one, like RecordVerificationCodeFailure.
--
-- period_id is the period the attempt was checked in. An attempt that
-- outlived it, because the account was reset and set up again meanwhile, is
-- not counted against the new one.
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
WHERE user_id = sqlc.arg(user_id)
  AND period_id = sqlc.arg(period_id);

-- name: ResetSecondFactorFailures :exec
-- Clears the count after an accepted factor, in the period the factor was
-- checked in and no other.
UPDATE user_two_factor
SET consecutive_failures = 0,
    locked_until = NULL,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND period_id = sqlc.arg(period_id)
  AND (consecutive_failures <> 0 OR locked_until IS NOT NULL);

-- name: GetUserTOTP :one
SELECT * FROM user_totp
WHERE user_id = $1;

-- name: UpsertPendingUserTOTP :execrows
-- Starts (or restarts) authenticator setup. Changes nothing (0 rows) when a
-- confirmed secret exists: that one has to be removed first.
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
-- Matching secret_sealed makes it a no-op when the authenticator app was
-- replaced since the code was checked: a code counts for the secret it
-- matched and no other.
UPDATE user_totp
SET last_used_step = sqlc.arg(step)
WHERE user_id = sqlc.arg(user_id)
  AND confirmed_at IS NOT NULL
  AND secret_sealed = sqlc.arg(secret_sealed)
  AND last_used_step < sqlc.arg(step);

-- name: DeleteUserTOTP :exec
DELETE FROM user_totp
WHERE user_id = $1;

-- name: DeletePendingUserTOTP :exec
-- Drops an authenticator setup that was started but not confirmed.
DELETE FROM user_totp
WHERE user_id = $1
  AND confirmed_at IS NULL;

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

-- name: CountUnusedUserRecoveryCodesInPeriod :one
-- How many recovery codes the account has left, if it is still in the period
-- named. No row when it is not: the codes it has now, if any, belong to
-- another period.
SELECT (
    SELECT count(*) FROM user_recovery_code c
    WHERE c.user_id = t.user_id
      AND c.used_at IS NULL
)::bigint AS unused
FROM user_two_factor t
WHERE t.user_id = sqlc.arg(user_id)
  AND t.period_id = sqlc.arg(period_id);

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

-- name: GetLiveLoginChallenge :one
-- Reads a pending sign-in without using up one of its attempts.
SELECT * FROM auth_login_challenge
WHERE token_hash = sqlc.arg(token_hash)
  AND consumed_at IS NULL
  AND expires_at > now()
  AND attempts < sqlc.arg(max_attempts)::integer;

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

-- name: ListUserPasskeys :many
-- The passkeys an account can use with this relying party, oldest first.
SELECT * FROM user_passkey
WHERE user_id = sqlc.arg(user_id)
  AND rp_id = sqlc.arg(rp_id)
ORDER BY created_at, id;

-- name: CreateUserPasskey :one
-- Returns no row when the credential is already registered, to this account
-- or to another.
INSERT INTO user_passkey (user_id, rp_id, credential_id, credential, name)
VALUES (
    sqlc.arg(user_id),
    sqlc.arg(rp_id),
    sqlc.arg(credential_id),
    sqlc.arg(credential),
    sqlc.arg(name)
)
ON CONFLICT (credential_id) DO NOTHING
RETURNING *;

-- name: RecordUserPasskeyUse :execrows
-- Stores the credential record as it stands after an accepted assertion
-- (signature counter, backup state).
UPDATE user_passkey
SET credential = sqlc.arg(credential),
    last_used_at = now()
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id);

-- name: RenameUserPasskey :one
UPDATE user_passkey
SET name = sqlc.arg(name)
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
RETURNING *;

-- name: DeleteUserPasskey :execrows
DELETE FROM user_passkey
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id);

-- name: DeleteUserPasskeys :exec
DELETE FROM user_passkey
WHERE user_id = $1;

-- name: CreatePasskeyCeremony :one
-- user_id is NULL for a direct_sign_in ceremony, and only for that one.
INSERT INTO user_passkey_ceremony (user_id, purpose, login_token_hash, session, expires_at)
VALUES (
    sqlc.narg(user_id),
    sqlc.arg(purpose),
    sqlc.narg(login_token_hash),
    sqlc.arg(session),
    now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision)
)
RETURNING id;

-- name: TakePasskeyCeremony :one
-- Single use: the request that deletes the row is the one that gets to answer
-- its challenge. It has to name the account, the purpose and, for a sign-in,
-- the pending sign-in the ceremony was started for.
DELETE FROM user_passkey_ceremony
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
  AND purpose = sqlc.arg(purpose)
  AND login_token_hash IS NOT DISTINCT FROM sqlc.narg(login_token_hash)
  AND expires_at > now()
RETURNING *;

-- name: TakeDirectSignInPasskeyCeremony :one
-- A ceremony started from the sign-in page belongs to no account, so it is
-- found by its ID alone. Single use, like the others.
DELETE FROM user_passkey_ceremony
WHERE id = sqlc.arg(id)
  AND user_id IS NULL
  AND purpose = 'direct_sign_in'
  AND expires_at > now()
RETURNING *;

-- name: ReplacePasskeyCeremonies :exec
-- Run before starting a ceremony: drops the one it replaces (same account,
-- purpose and pending sign-in) and the account's expired ones.
DELETE FROM user_passkey_ceremony
WHERE user_id = sqlc.arg(user_id)
  AND (
    expires_at <= now()
    OR (purpose = sqlc.arg(purpose)
        AND login_token_hash IS NOT DISTINCT FROM sqlc.narg(login_token_hash))
  );

-- name: DeletePasskeyCeremoniesByPurpose :exec
DELETE FROM user_passkey_ceremony
WHERE user_id = sqlc.arg(user_id)
  AND purpose = sqlc.arg(purpose);

-- name: DeleteExpiredPasskeyCeremonies :exec
DELETE FROM user_passkey_ceremony
WHERE expires_at < now() - interval '1 hour';

-- name: DeleteExpiredDirectSignInPasskeyCeremonies :exec
-- Run before starting a ceremony from the sign-in page. Anyone can start
-- one, so they are dropped as soon as they expire; user_id IS NULL finds them
-- through the user_id index.
DELETE FROM user_passkey_ceremony
WHERE user_id IS NULL
  AND expires_at <= now();

-- name: DeletePasskeyCeremoniesByUser :exec
DELETE FROM user_passkey_ceremony
WHERE user_id = $1;
