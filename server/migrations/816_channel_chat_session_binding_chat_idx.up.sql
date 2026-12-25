-- MUL-11143: MoveChannelChat moves every binding of a chat, retired
-- generations included, so it cannot use the active-only route index from 421.
-- Without this index both of its lookups scan the whole table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_channel_chat_session_binding_chat
    ON channel_chat_session_binding (installation_id, channel_chat_id);
