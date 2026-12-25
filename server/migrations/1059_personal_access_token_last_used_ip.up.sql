-- Address a personal access token was last used from. Written only when it
-- changes, so steady use from one address costs no extra writes.
ALTER TABLE personal_access_token ADD COLUMN IF NOT EXISTS last_used_ip INET;
