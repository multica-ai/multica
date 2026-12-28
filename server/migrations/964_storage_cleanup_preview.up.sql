-- A storage cleanup preview (MUL-11338): the attachments a workspace admin was
-- shown as deletable, pinned when the preview was read. The cleanup deletes
-- only pinned attachments that still have the owner pinned with them and
-- still qualify, so it never deletes one the admin did not see: an issue
-- closed, a draft linked, or an attachment moved to another issue after the
-- preview is left alone.
--
-- storage_cleanup_preview is the preview; created_at is the preview time,
-- and every age offered is measured back from it. A preview can be run for a
-- day, and creating a preview deletes expired ones.
-- storage_cleanup_preview_attachment holds its attachments, each with the
-- issue_id and comment_id it had then (NULL for an owner it did not have).
--
-- Both primary keys lead with workspace_id, which is what workspace deletion
-- removes these rows by. Inserts take the workspace write fence, so none
-- lands after workspace deletion. No foreign keys (repo rule).
CREATE TABLE IF NOT EXISTS storage_cleanup_preview (
    workspace_id UUID NOT NULL,
    id UUID NOT NULL,
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (workspace_id, id)
);

CREATE TABLE IF NOT EXISTS storage_cleanup_preview_attachment (
    workspace_id UUID NOT NULL,
    preview_id UUID NOT NULL,
    attachment_id UUID NOT NULL,
    issue_id UUID,
    comment_id UUID,
    PRIMARY KEY (workspace_id, preview_id, attachment_id)
);
