-- Lookup index for joins and previews by invite code hash.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS workspace_share_link_code_hash_uidx
    ON workspace_share_link (code_hash);
