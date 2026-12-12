ALTER TABLE channel_chat_context_generation DROP COLUMN IF EXISTS open_access;

-- Accepted turns have no drop reason; they go before the column is tightened
-- again.
DELETE FROM channel_inbound_audit WHERE drop_reason IS NULL;

ALTER TABLE channel_inbound_audit ALTER COLUMN drop_reason SET NOT NULL;
ALTER TABLE channel_inbound_audit
    DROP COLUMN IF EXISTS actor_kind,
    DROP COLUMN IF EXISTS channel_sender_id;

ALTER TABLE channel_installation
    DROP COLUMN IF EXISTS group_open_access_updated_by,
    DROP COLUMN IF EXISTS group_open_access_updated_at,
    DROP COLUMN IF EXISTS group_open_access_enabled;
