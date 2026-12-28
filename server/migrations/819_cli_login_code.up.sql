-- MUL-11130: one-time codes for `multica login --remote`.
--
-- The signed-in browser mints a code bound to the PKCE S256 challenge the CLI
-- generated; the CLI redeems it with the matching verifier. Only a SHA-256
-- digest of the code is stored. A row is deleted when it is redeemed, and
-- expired rows are swept whenever a new code is minted, so the table only ever
-- holds codes from the last few minutes and needs no secondary index.
-- No foreign keys (repo rule): account deletion removes a user's rows in
-- application code.
CREATE TABLE IF NOT EXISTS cli_login_code (
    code_hash      TEXT PRIMARY KEY,
    user_id        UUID NOT NULL,
    code_challenge TEXT NOT NULL,
    expires_at     TIMESTAMPTZ NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
