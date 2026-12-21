-- A storage cleanup preview (MUL-11338): the attachments a workspace admin was
-- shown as deletable, pinned when the preview was read. The cleanup deletes
-- only attachments in this set, re-checking each against the current state,
-- so it never deletes one the admin did not see: an issue closed, or a draft
-- linked to a closed issue, after the preview is left alone.
--
-- created_at is the preview time; every age offered is measured back from it.
-- Rows are short-lived: the cleanup rejects a preview older than a day, and
-- creating a preview deletes expired ones. The primary key leads with
-- workspace_id, which is what workspace deletion removes these rows by. No
-- foreign keys (repo rule).
CREATE TABLE IF NOT EXISTS storage_cleanup_preview (
    workspace_id UUID NOT NULL,
    id UUID NOT NULL,
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    attachment_ids UUID[] NOT NULL,
    PRIMARY KEY (workspace_id, id)
);
