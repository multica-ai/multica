-- Self-service account deletion (MUL-10578).
--
-- A deleted account keeps its "user" row as a tombstone: the id stays so the
-- issues, comments and docs it authored keep a valid author, while every
-- personal field is cleared and deleted_at is set. Every authentication path
-- refuses an account whose deleted_at is set.
ALTER TABLE "user" ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

-- A verification code is redeemable only for the purpose it was sent for, so
-- a sign-in code can never confirm an account deletion and the two flows never
-- invalidate each other's codes. Rows written before this column existed, and
-- rows a pre-upgrade replica writes during a rolling deploy, are sign-in codes.
ALTER TABLE verification_code
    ADD COLUMN IF NOT EXISTS purpose TEXT NOT NULL DEFAULT 'login'
        CHECK (purpose IN ('login', 'account_deletion'));

-- One row per deleted account. The deletion request commits the tombstone and
-- this row together; the cleanup job then works through the remaining steps
-- (leaving workspaces, removing personal data, stored objects, external
-- systems), recording progress in step/report so an interrupted run resumes.
-- No email or name is stored here. pending_object_keys holds stored objects
-- whose rows the cleanup already deleted, written in the same transaction and
-- removed only once storage confirms the delete; it is kept out of report so
-- rewriting the report can never drop one.
CREATE TABLE IF NOT EXISTS account_deletion (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL,
    status TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'completed')),
    step TEXT NOT NULL DEFAULT 'workspaces',
    report JSONB NOT NULL DEFAULT '{}'::jsonb,
    pending_object_keys TEXT[] NOT NULL DEFAULT '{}',
    requested_via TEXT NOT NULL DEFAULT 'unknown',
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at TIMESTAMPTZ
);
