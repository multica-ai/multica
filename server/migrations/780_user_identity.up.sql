-- External identities bound to a user: an OIDC (issuer, subject) pair. Once
-- bound, a login resolves the user by subject, so an email change at the
-- identity provider keeps the same account. No foreign key on user_id; the
-- rows are removed with the user in application code.
CREATE TABLE IF NOT EXISTS user_identity (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    email TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_login_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
