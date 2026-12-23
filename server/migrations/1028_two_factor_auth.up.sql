-- Two-step verification (MUL-11964): a second factor after the email code or
-- Google sign-in. This migration adds the tables for authenticator-app codes
-- (TOTP) and recovery codes.
--
-- No foreign keys (repo rule): account deletion removes a user's rows in
-- application code.

-- One row per account that has two-step verification on. It also carries the
-- failed-attempt counter shared by every second-factor method, so guessing
-- authenticator codes and guessing recovery codes lock the account together.
--
-- period_id tells one stretch of it being on from the next: turning it off
-- deletes the row, and turning it on again makes a new one with a new value.
-- A change that was authorized during one stretch is applied only while that
-- stretch lasts.
CREATE TABLE IF NOT EXISTS user_two_factor (
    user_id              UUID PRIMARY KEY,
    period_id            UUID NOT NULL DEFAULT gen_random_uuid(),
    enabled_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    locked_until         TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The authenticator secret, sealed with MULTICA_TWO_FACTOR_SECRET_KEY. A row
-- with confirmed_at NULL is a setup in progress: it is replaced when setup
-- starts again and counts for nothing until a code from it is confirmed.
-- last_used_step is the newest 30-second step a code was accepted for; a code
-- for that step or an earlier one is refused, so a code works once.
CREATE TABLE IF NOT EXISTS user_totp (
    user_id        UUID PRIMARY KEY,
    secret_sealed  BYTEA NOT NULL,
    confirmed_at   TIMESTAMPTZ,
    last_used_step BIGINT NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Recovery codes, stored as SHA-256 digests. A code is redeemed once
-- (used_at); generating a new set deletes the old one.
CREATE TABLE IF NOT EXISTS user_recovery_code (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL,
    code_hash  TEXT NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, code_hash)
);

-- A sign-in that passed its first factor and is waiting for the second. The
-- client holds an opaque token; only its SHA-256 digest is stored. It is not a
-- session: it can only be exchanged for one together with a second factor,
-- once, within attempts and expires_at.
CREATE TABLE IF NOT EXISTS auth_login_challenge (
    token_hash   TEXT PRIMARY KEY,
    user_id      UUID NOT NULL,
    first_factor TEXT NOT NULL CHECK (first_factor IN ('email', 'google')),
    attempts     INTEGER NOT NULL DEFAULT 0,
    expires_at   TIMESTAMPTZ NOT NULL,
    consumed_at  TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
