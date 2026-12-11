-- Agent-supplied history is never an input to event wakeups (including
-- unfiltered and direct-member approval waits), even on later deletion.
DROP TRIGGER capture_comment_wakeup ON comment;
CREATE TRIGGER capture_comment_wakeup_insert AFTER INSERT ON comment
    FOR EACH ROW WHEN (NEW.actor_source IS DISTINCT FROM 'agent_supplied')
    EXECUTE FUNCTION capture_comment_wakeup();
CREATE TRIGGER capture_comment_wakeup_update AFTER UPDATE ON comment
    FOR EACH ROW WHEN (OLD.actor_source IS DISTINCT FROM 'agent_supplied'
                   AND NEW.actor_source IS DISTINCT FROM 'agent_supplied')
    EXECUTE FUNCTION capture_comment_wakeup();
CREATE TRIGGER capture_comment_wakeup_delete AFTER DELETE ON comment
    FOR EACH ROW WHEN (OLD.actor_source IS DISTINCT FROM 'agent_supplied')
    EXECUTE FUNCTION capture_comment_wakeup();

-- Keeping the dedicated insert in this migration makes a newer server on a
-- pre-migration database fail before writing a comment with wakeups enabled.
CREATE FUNCTION insert_agent_supplied_comment(
    p_id uuid, p_issue_id uuid, p_workspace_id uuid, p_author_id uuid, p_content text, p_parent_id uuid
) RETURNS SETOF comment LANGUAGE sql AS $$
    INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, parent_id, actor_source)
    SELECT p_id, i.id, i.workspace_id, 'member', p_author_id, p_content,
           'comment', p_parent_id, 'agent_supplied'
    FROM issue i
    WHERE i.id = p_issue_id AND i.workspace_id = p_workspace_id
    RETURNING *;
$$;
