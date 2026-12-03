-- Allow Sync-now mirrored issues to stamp origin_type='jira' +
-- origin_id=<jira_connection.id>. Widens the CHECK as NOT VALID so the
-- ACCESS EXCLUSIVE lock stays brief; 769 validates.
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
    CHECK (origin_type IN (
        'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
        'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'jira'
    ))
    NOT VALID;
