-- Avoid firing search_index_change upserts on non-indexed issue bumps
-- (position, revision, updated_at, last_activity_at, first_executed_at).
DROP TRIGGER IF EXISTS trg_issue_search_index_change ON issue;
CREATE TRIGGER trg_issue_search_index_change
AFTER INSERT OR DELETE ON issue
FOR EACH ROW
WHEN (current_setting('multica.workspace_teardown', true) IS DISTINCT FROM 'on')
EXECUTE FUNCTION record_search_index_change('issue');

DROP TRIGGER IF EXISTS trg_issue_update_search_index_change ON issue;
CREATE TRIGGER trg_issue_update_search_index_change
AFTER UPDATE OF title, description, status, priority, project_id, assignee_id, assignee_type, number, parent_issue_id, metadata, properties ON issue
FOR EACH ROW
WHEN (current_setting('multica.workspace_teardown', true) IS DISTINCT FROM 'on')
EXECUTE FUNCTION record_search_index_change('issue');
