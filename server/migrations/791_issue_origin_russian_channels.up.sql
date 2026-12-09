-- Allow issues created by MAX and eXpress using the shared /issue command.
-- Validate separately to release the ACCESS EXCLUSIVE lock before scanning.
ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
    CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'max_chat', 'express_chat'))
    NOT VALID;
