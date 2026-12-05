-- Jira Cloud integration (connection + pull-sync slice for #1634):
-- per-workspace API-token connections plus the link table that maps a Jira
-- issue to the Multica issue mirrored from it.
--
-- Follows the VCS integration model (migration 216). Secrets are stored as
-- base64-encoded secretbox ciphertext under MULTICA_JIRA_SECRET_KEY.
--
-- This slice is pull-sync only (Settings → Sync now). Inbound Jira webhooks
-- and outbound status sync are deliberately out of scope.
--
-- No foreign keys or cascades (project migration rules). Secondary indexes
-- live in follow-up single-statement CREATE INDEX CONCURRENTLY migrations.

CREATE TABLE IF NOT EXISTS jira_connection (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id        UUID NOT NULL,
    base_url            TEXT NOT NULL,
    account_email       TEXT NOT NULL,
    api_token_encrypted TEXT NOT NULL,
    connected_by_id     UUID,
    -- Optional JQL for Sync now. NULL/empty → application default
    -- `assignee = currentUser()`.
    jql                 TEXT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, base_url)
);

CREATE TABLE IF NOT EXISTS jira_issue_link (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id     UUID NOT NULL,
    connection_id    UUID NOT NULL,
    jira_issue_key   TEXT NOT NULL,
    jira_issue_id    TEXT NOT NULL,
    multica_issue_id UUID NOT NULL,
    sync_status      TEXT NOT NULL DEFAULT 'synced'
        CHECK (sync_status IN ('synced', 'pending', 'error')),
    last_inbound_at  TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (connection_id, jira_issue_key)
);
