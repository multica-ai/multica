-- One-time codes for `multica login --remote` (MUL-11130). See
-- server/internal/handler/cli_login_code.go for the flow.

-- name: CreateCLILoginCode :execrows
-- Inserts nothing (0 rows) when a login through this challenge already
-- succeeded within the retention period: that sign-in link is used up.
INSERT INTO cli_login_code (code_hash, user_id, code_challenge, expires_at)
SELECT
    sqlc.arg(code_hash),
    sqlc.arg(user_id),
    sqlc.arg(code_challenge),
    now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision)
WHERE NOT EXISTS (
    SELECT 1 FROM cli_login_code
    WHERE code_challenge = sqlc.arg(code_challenge)
      AND consumed_at > now() - make_interval(secs => sqlc.arg(consumed_retention_seconds)::double precision)
);

-- name: ConsumeCLILoginCode :one
-- Single use, and only by the CLI that started the login: a code is redeemed
-- only when it and the challenge derived from the CLI's PKCE verifier both
-- match an unexpired, unredeemed code. A wrong verifier leaves the code
-- redeemable by its rightful CLI until it expires.
--
-- The redeemed row stays as the marker that the link is used up: consumed_at
-- is set and expires_at moves to now, so no server version can redeem it
-- again. The link's other unredeemed codes are deleted.
WITH consumed AS (
    UPDATE cli_login_code AS c
    SET consumed_at = now(),
        expires_at = now()
    WHERE c.code_hash = sqlc.arg(code_hash)
      AND c.code_challenge = sqlc.arg(code_challenge)
      AND c.consumed_at IS NULL
      AND c.expires_at > now()
    RETURNING c.user_id
), unredeemed AS (
    DELETE FROM cli_login_code AS u
    WHERE u.code_challenge = sqlc.arg(code_challenge)
      AND u.code_hash <> sqlc.arg(code_hash)
      AND u.consumed_at IS NULL
      AND EXISTS (SELECT 1 FROM consumed)
)
SELECT consumed.user_id FROM consumed;

-- name: DeleteExpiredCLILoginCodes :exec
-- Removes expired codes, and used-link markers once their retention passes.
-- The two kinds are deleted separately so each reads its own partial index
-- (idx_cli_login_code_unredeemed_expires, idx_cli_login_code_consumed) instead
-- of the whole table; an OR of both would scan every row.
WITH expired_codes AS (
    DELETE FROM cli_login_code
    WHERE consumed_at IS NULL
      AND expires_at <= now()
)
DELETE FROM cli_login_code
WHERE consumed_at IS NOT NULL
  AND consumed_at <= now() - make_interval(secs => sqlc.arg(consumed_retention_seconds)::double precision)
  AND expires_at <= now();

-- name: DeleteCLILoginCodesByUser :exec
DELETE FROM cli_login_code
WHERE user_id = $1;
