CREATE TABLE feishu_issue_topic (
    issue_id uuid PRIMARY KEY REFERENCES issue(id) ON DELETE CASCADE,
    installation_id uuid NOT NULL REFERENCES channel_installation(id) ON DELETE CASCADE,
    binding_generation text NOT NULL,
    chat_id text NOT NULL,
    root_message_id text,
    root_confirmed boolean NOT NULL DEFAULT false
);
