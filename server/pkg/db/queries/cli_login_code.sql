-- One-time codes for `multica login --remote` (MUL-11130). See
-- server/internal/handler/cli_login_code.go for the flow.

-- name: CreateCLILoginCode :exec
INSERT INTO cli_login_code (code_hash, user_id, code_challenge, expires_at)
VALUES (
    sqlc.arg(code_hash),
    sqlc.arg(user_id),
    sqlc.arg(code_challenge),
    now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision)
);

-- name: ConsumeCLILoginCode :one
-- Single use, and only by the CLI that started the login: the row is deleted
-- only when the code and the challenge derived from the CLI's PKCE verifier
-- both match an unexpired code. A wrong verifier leaves the code redeemable
-- by its rightful CLI until it expires.
DELETE FROM cli_login_code
WHERE code_hash = sqlc.arg(code_hash)
  AND code_challenge = sqlc.arg(code_challenge)
  AND expires_at > now()
RETURNING user_id;

-- name: DeleteExpiredCLILoginCodes :exec
DELETE FROM cli_login_code
WHERE expires_at <= now();

-- name: DeleteCLILoginCodesByUser :exec
DELETE FROM cli_login_code
WHERE user_id = $1;
