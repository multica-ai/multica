-- The chat platform's display name for the account a binding link was minted
-- for, shown on the confirmation page and kept on the binding afterwards.
-- Empty when the platform does not provide one.
ALTER TABLE channel_binding_token
    ADD COLUMN IF NOT EXISTS channel_user_name TEXT NOT NULL DEFAULT '';
