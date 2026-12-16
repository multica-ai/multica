-- Account deletion (MUL-10631) removes the account's user-scoped plugin storage
-- across installations; the unique key leads with the installation.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_plugin_storage_user_scope ON plugin_storage (scope_id) WHERE scope_type = 'user';
