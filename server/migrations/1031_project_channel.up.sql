SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

-- Only explicitly public messages belong here. Never backfill a private chat.
CREATE TABLE IF NOT EXISTS project_channel_post (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    -- For requests and supplements, id is also the immutable user chat_message.id.
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    author_id uuid NOT NULL,
    request_id uuid NOT NULL,
    root_id uuid NOT NULL,
    reply_id uuid,
    body text NOT NULL,
    excerpt text NOT NULL DEFAULT '',
    broadcast boolean NOT NULL DEFAULT false,
    session_id uuid,
    lead_id uuid,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (workspace_id, project_id, id),
    UNIQUE (workspace_id, project_id, author_id, request_id)
);
CREATE TABLE IF NOT EXISTS project_channel_reader (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    user_id uuid NOT NULL,
    root_id uuid NOT NULL,
    following boolean,
    seen_at timestamptz,
    PRIMARY KEY (workspace_id, project_id, user_id, root_id)
);

-- Existing schedules keep their private destination until explicitly reconfigured.
ALTER TABLE project ADD COLUMN IF NOT EXISTS channel_checkin_user_id uuid;
ALTER TABLE project_channel_post ADD COLUMN IF NOT EXISTS proactive boolean NOT NULL DEFAULT false;
