-- Account deletion (MUL-10631) removes the account's notification preferences
-- in every workspace it ever joined; the unique key leads with the workspace.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_notification_preference_user ON notification_preference (user_id);
