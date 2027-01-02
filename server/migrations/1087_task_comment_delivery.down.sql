DROP TRIGGER IF EXISTS withdraw_task_comment_drafts ON comment;
DROP TRIGGER IF EXISTS withdraw_task_comment_drafts ON agent_task_queue;
-- A server without reply recovery cannot finish these posts or their
-- notifications. Check after locking both trigger owners, in the same
-- transaction, so no writer can slip a new draft past the check.
DO $$
BEGIN
    IF to_regclass('task_comment_delivery') IS NOT NULL THEN
        LOCK TABLE task_comment_delivery IN ACCESS EXCLUSIVE MODE;
        IF EXISTS (SELECT 1 FROM task_comment_delivery) OR EXISTS (
            SELECT 1 FROM issue_pending_report
            WHERE owed_by_task_id IS NOT NULL AND created_at = 'infinity'
        ) THEN
            RAISE EXCEPTION 'drain task comment deliveries and notifications before rolling back reply recovery';
        END IF;
    END IF;
END $$;

DROP FUNCTION IF EXISTS withdraw_task_comment_drafts();
DROP TABLE IF EXISTS task_comment_delivery;
