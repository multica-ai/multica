DROP TABLE IF EXISTS password_login_lockout;

ALTER TABLE "user"
    DROP COLUMN IF EXISTS password_hash,
    DROP COLUMN IF EXISTS password_set_at;
