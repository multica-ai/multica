-- Per-status agent parking control (MUL-11419).
--
-- Adds parks_agent to issue_status so workspaces can configure whether
-- assigning an agent or squad in a status parks work (true) or auto-starts it
-- (false). Existing workspaces keep backlog parked so staged sub-issue
-- orchestration and existing user expectations stay unchanged; newly created
-- workspaces seed backlog with parks_agent = false.
--
-- ADD COLUMN with a constant NOT NULL DEFAULT is metadata-only in PostgreSQL
-- 11+. Backfilling key = 'backlog' touches at most one row per workspace.
ALTER TABLE issue_status ADD COLUMN IF NOT EXISTS parks_agent BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE issue_status SET parks_agent = TRUE WHERE key = 'backlog' AND NOT parks_agent;
