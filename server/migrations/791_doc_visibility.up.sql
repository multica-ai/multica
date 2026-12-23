-- MUL-10895: Personal (private) docs and doc folders within a workspace.
-- 'workspace' keeps today's behavior (shared with every non-guest member);
-- 'private' is visible only to owner_id (and runs acting for them).
--
-- Constant default + nullable owner_id keeps this catalog-only (no table scan
-- under ACCESS EXCLUSIVE lock), matching 630_project_visibility. Values and
-- (visibility, owner_id) pairing are enforced in application code.
ALTER TABLE doc_folder ADD COLUMN IF NOT EXISTS visibility TEXT NOT NULL DEFAULT 'workspace';
ALTER TABLE doc_folder ADD COLUMN IF NOT EXISTS owner_id UUID;
ALTER TABLE doc ADD COLUMN IF NOT EXISTS visibility TEXT NOT NULL DEFAULT 'workspace';
ALTER TABLE doc ADD COLUMN IF NOT EXISTS owner_id UUID;
