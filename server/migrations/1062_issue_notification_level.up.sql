-- A member can mute an issue without subscribing to it. Keep this independent
-- of subscription reasons and unsubscribe tombstones. No row means inherit.
CREATE TABLE issue_notification_level (
    workspace_id UUID NOT NULL,
    issue_id UUID NOT NULL,
    user_id UUID NOT NULL,
    level TEXT NOT NULL CHECK (level IN ('all', 'mentions', 'mute')),
    PRIMARY KEY (issue_id, user_id)
);
