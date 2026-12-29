-- Two-step verification for runs on a machine (MUL-12583).
--
-- No foreign keys (repo rule): account deletion removes a user's rows in
-- application code.

-- A protected target and how long one verification lasts. No row means the
-- target is not protected.
--
-- The target is a machine, not a machine in one workspace: a daemon registers
-- itself in every workspace its owner belongs to, so protection that named a
-- workspace could be stepped around by creating another one. target_id is the
-- daemon_id its runtimes carry, or the runtime id for one without a
-- daemon_id. owner_id is part of the key because daemon ids are chosen by the
-- client and may repeat between accounts.
CREATE TABLE IF NOT EXISTS two_factor_policy (
    target_type    TEXT NOT NULL CHECK (target_type IN ('machine')),
    owner_id       UUID NOT NULL,
    target_id      TEXT NOT NULL,
    window_seconds INTEGER NOT NULL CHECK (window_seconds BETWEEN 300 AND 86400),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (target_type, owner_id, target_id)
);

-- Every change to a policy. window_seconds is NULL where protection was turned
-- off.
CREATE TABLE IF NOT EXISTS two_factor_policy_change (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    target_type    TEXT NOT NULL,
    owner_id       UUID NOT NULL,
    target_id      TEXT NOT NULL,
    window_seconds INTEGER,
    changed_by     UUID NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One verification by one person for one target. Rows are kept after they
-- expire: a released run names the grant that released it.
--
-- period_id is the stretch of the account's two-step verification (1044) the
-- grant was given in, so turning that off or resetting it ends the grant.
CREATE TABLE IF NOT EXISTS two_factor_grant (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID NOT NULL,
    period_id   UUID NOT NULL,
    target_type TEXT NOT NULL,
    owner_id    UUID NOT NULL,
    target_id   TEXT NOT NULL,
    method      TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ
);
