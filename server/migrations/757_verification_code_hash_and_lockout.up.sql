-- Store HMAC-SHA256 verification code digests instead of plaintext codes and
-- track per-email consecutive verification failures for cross-code lockout.
-- Keeping `code` with DEFAULT '' lets pre-upgrade replicas keep reading/writing
-- during rolling deployments while upgraded replicas stop persisting plaintext.
-- The unique index on verification_code_lockout(email) is built concurrently
-- in 758.
ALTER TABLE verification_code
    ADD COLUMN IF NOT EXISTS code_hash TEXT NOT NULL DEFAULT '',
    ALTER COLUMN code SET DEFAULT '';

CREATE TABLE IF NOT EXISTS verification_code_lockout (
    email TEXT NOT NULL,
    consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    locked_until TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
