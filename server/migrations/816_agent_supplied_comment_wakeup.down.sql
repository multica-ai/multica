-- Do not re-enable wakeups for existing agent-supplied history.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM comment WHERE actor_source = 'agent_supplied')
       OR EXISTS (SELECT 1 FROM comment_idempotency_receipt WHERE actor_type = 'agent_supplied') THEN
        RAISE EXCEPTION 'cannot remove agent-supplied comment wakeup protection while its history or receipts exist';
    END IF;
END $$;
DROP FUNCTION insert_agent_supplied_comment(uuid, uuid, uuid, uuid, text, uuid);
DROP TRIGGER capture_comment_wakeup_insert ON comment;
DROP TRIGGER capture_comment_wakeup_update ON comment;
DROP TRIGGER capture_comment_wakeup_delete ON comment;
CREATE TRIGGER capture_comment_wakeup AFTER INSERT OR UPDATE OR DELETE ON comment
    FOR EACH ROW EXECUTE FUNCTION capture_comment_wakeup();
