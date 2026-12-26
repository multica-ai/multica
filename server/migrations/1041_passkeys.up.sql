-- Passkeys (MUL-11964): a second factor next to the authenticator codes and
-- recovery codes of 1036, and a way to sign in on their own.
--
-- No foreign keys (repo rule): account deletion removes a user's rows in
-- application code.

-- One row per passkey registered to an account. credential is the credential
-- record the WebAuthn library checks an assertion against (public key, flags,
-- signature counter), stored as the JSON that library defines. rp_id is the
-- relying party the passkey was registered for: a passkey answers to that one
-- only, so the rows of an earlier relying party ID are left out rather than
-- offered and failing.
CREATE TABLE IF NOT EXISTS user_passkey (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       UUID NOT NULL,
    rp_id         TEXT NOT NULL,
    credential_id BYTEA NOT NULL,
    credential    JSONB NOT NULL,
    name          TEXT NOT NULL,
    last_used_at  TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (credential_id)
);

-- A WebAuthn ceremony between its two requests: the server hands out a
-- challenge and the browser brings it back signed. session is what the
-- library needs to check that answer. The row is deleted when it is answered,
-- so a challenge is answered once.
--
-- purpose keeps a challenge to the flow it was issued for. A sign_in ceremony
-- also names the pending sign-in it belongs to (auth_login_challenge.token_hash).
-- A direct_sign_in ceremony is started from the sign-in page, before any
-- account is known, and is the only kind without a user_id: the passkey that
-- answers it names the account.
CREATE TABLE IF NOT EXISTS user_passkey_ceremony (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id          UUID,
    purpose          TEXT NOT NULL CHECK (purpose IN ('register', 'verify', 'sign_in', 'direct_sign_in')),
    login_token_hash TEXT,
    session          JSONB NOT NULL,
    expires_at       TIMESTAMPTZ NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((user_id IS NULL) = (purpose = 'direct_sign_in'))
);
