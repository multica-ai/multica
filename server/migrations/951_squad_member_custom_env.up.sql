-- Per-member environment variables. squad_member.custom_env is layered over
-- agent.custom_env when the agent runs as a member of this squad, so one agent
-- can carry different settings in each squad it belongs to.
--
-- Values are secret material with the same storage contract as
-- agent.custom_env (migration 759, server/internal/agentsecret):
-- custom_env_sealed is the AES-256-GCM sibling that is authoritative when
-- non-NULL, and custom_env then holds the inert '{}' that a binary predating
-- the column reads as "no variables".
--
-- They are readable only through the member env endpoint; the squad member
-- list exposes a key count, never the map. Both additions are metadata-only.
ALTER TABLE squad_member
    ADD COLUMN IF NOT EXISTS custom_env JSONB NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS custom_env_sealed BYTEA;

COMMENT ON COLUMN squad_member.custom_env IS
    'Member-level environment variables, layered over agent.custom_env when the agent runs as a member of this squad. Holds ''{}'' while custom_env_sealed is set.';
COMMENT ON COLUMN squad_member.custom_env_sealed IS
    'AES-256-GCM sealed custom_env JSON (agentsecret v1). Authoritative when non-NULL; custom_env then holds ''{}''.';
