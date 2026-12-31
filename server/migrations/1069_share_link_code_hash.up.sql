-- MUL-10316: look share links up by the SHA-256 of their code and keep the
-- code itself sealed. See server/internal/agentsecret for the format.
--
-- code_hash (hex) is what joins and previews match. The code stays readable
-- for admins who copy the link again: in code_sealed when data key encryption
-- is configured (code is then NULL), otherwise in code. SQL cannot seal, so
-- existing codes stay in code until `agent_secrets encrypt` runs.
--
-- A replica of the previous build keeps working on rows whose code is still
-- there, and what it inserts (no code_hash) is matched by code.
ALTER TABLE workspace_share_link
    ADD COLUMN IF NOT EXISTS code_hash TEXT,
    ADD COLUMN IF NOT EXISTS code_sealed BYTEA,
    ALTER COLUMN code DROP NOT NULL;

COMMENT ON COLUMN workspace_share_link.code_hash IS
    'Hex SHA-256 of the invite code; joins and previews look links up by it.';
COMMENT ON COLUMN workspace_share_link.code_sealed IS
    'AES-256-GCM sealed invite code (agentsecret v1). Authoritative when non-NULL; code then holds NULL.';

-- Links from before 2026-11-29 stop working; an admin creates a new one.
UPDATE workspace_share_link
SET is_active = false
WHERE is_active = true AND created_at < '2026-11-29 00:00:00+00';

-- The rest keep working, under the limits new links get: 7 days and 100 more
-- joins where the link had no limit, and never more than 30 days from now.
UPDATE workspace_share_link
SET code_hash = encode(sha256(convert_to(code, 'UTF8')), 'hex'),
    expires_at = LEAST(COALESCE(expires_at, now() + interval '7 days'), now() + interval '30 days'),
    max_uses = COALESCE(max_uses, use_count + 100)
WHERE is_active = true AND code_hash IS NULL AND code IS NOT NULL;
