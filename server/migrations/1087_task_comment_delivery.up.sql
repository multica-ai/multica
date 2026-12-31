-- One row per unfinished task CLI post. Completing a run can reserve a
-- draft. Once posted, keep the revision and a digest, not another copy
-- of the text. A pin changes the revision without changing the input.
CREATE TABLE IF NOT EXISTS task_comment_delivery (
    comment_id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL,
    issue_id UUID NOT NULL,
    task_id UUID NOT NULL,
    parent_id UUID,
    draft TEXT,
    comment_revision BIGINT,
    content_hash BYTEA,
    confirmed BOOLEAN NOT NULL DEFAULT FALSE,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((draft IS NULL) <> (comment_revision IS NULL)),
    CHECK ((draft IS NULL) = (content_hash IS NOT NULL))
);

-- Old replicas only touch the task or its parent comment. Withdraw the
-- draft in that transaction: a poster that read it before the cleanup must
-- lose its conditional UPDATE and roll back the comment. A published reply
-- has no draft and keeps its own notification and delivery obligations.
CREATE OR REPLACE FUNCTION withdraw_task_comment_drafts() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    cleared_task uuid;
    removed_parent uuid;
    parent_workspace uuid;
BEGIN
    IF TG_TABLE_NAME = 'agent_task_queue' THEN
        IF TG_OP = 'UPDATE' AND NEW.transcript_purged_at IS NULL THEN
            RETURN NULL;
        END IF;
        cleared_task := OLD.id;
    ELSE
        IF TG_OP = 'UPDATE' AND NEW.deleted_at IS NULL THEN
            RETURN NULL;
        END IF;
        removed_parent := OLD.id;
        parent_workspace := OLD.workspace_id;
    END IF;

    WITH withdrawn AS (
        DELETE FROM task_comment_delivery
        WHERE draft IS NOT NULL AND issue_id = OLD.issue_id
          AND (task_id = cleared_task OR (workspace_id = parent_workspace AND parent_id = removed_parent))
        RETURNING workspace_id, issue_id, comment_id, task_id
    )
    DELETE FROM issue_pending_report p USING withdrawn w
    WHERE p.workspace_id = w.workspace_id AND p.issue_id = w.issue_id
      AND p.comment_id = w.comment_id AND p.owed_by_task_id = w.task_id AND NOT p.reply_posted;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS withdraw_task_comment_drafts ON agent_task_queue;
CREATE TRIGGER withdraw_task_comment_drafts
AFTER UPDATE OF transcript_purged_at OR DELETE ON agent_task_queue
FOR EACH ROW WHEN (OLD.issue_id IS NOT NULL)
EXECUTE FUNCTION withdraw_task_comment_drafts();

DROP TRIGGER IF EXISTS withdraw_task_comment_drafts ON comment;
CREATE TRIGGER withdraw_task_comment_drafts
AFTER UPDATE OF deleted_at OR DELETE ON comment
FOR EACH ROW EXECUTE FUNCTION withdraw_task_comment_drafts();
