-- MUL-11143: a Feishu / Lark Device Flow authorization remembers the
-- connection's auth_version when it starts and activates only that same
-- version. Disconnecting the account or switching it to another app bumps the
-- version, so an authorization begun before either one leaves the connection
-- as it is.
ALTER TABLE lark_app_connection
    ADD COLUMN IF NOT EXISTS auth_version BIGINT NOT NULL DEFAULT 0;
