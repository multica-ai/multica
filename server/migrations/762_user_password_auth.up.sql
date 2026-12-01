-- Local email/password authentication for self-hosted deployments.
--
-- A user row with password_hash set can sign in through
-- POST /auth/password/login. Rows created by the email-code, Google, and
-- invitation flows keep NULL and their sign-in paths are unchanged.
ALTER TABLE "user"
    ADD COLUMN IF NOT EXISTS password_hash TEXT,
    ADD COLUMN IF NOT EXISTS password_set_at TIMESTAMPTZ;

-- Per-email lockout for password sign-in, kept separate from
-- verification_code_lockout so a run of wrong passwords cannot also lock
-- email-code sign-in (and vice versa). The unique index on email is built
-- concurrently in 763.
CREATE TABLE IF NOT EXISTS password_login_lockout (
    email TEXT NOT NULL,
    consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    locked_until TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
