-- Group open access for a channel installation.
--
-- With the switch on, anyone who can @-mention the bot in a group chat it
-- belongs to gets a reply, whether or not they are a workspace member. The
-- inbound pipeline reads the column for every message, so turning it off
-- takes effect on the next one.

ALTER TABLE channel_installation
    ADD COLUMN IF NOT EXISTS group_open_access_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS group_open_access_updated_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS group_open_access_updated_by UUID;

-- The inbound audit now records accepted open-access turns as well as drops:
-- drop_reason is NULL for an accepted turn and actor_kind names the identity
-- the sender was admitted under. channel_sender_id is the channel-native id
-- of whoever sent the event, on both kinds of row.
ALTER TABLE channel_inbound_audit
    ADD COLUMN IF NOT EXISTS channel_sender_id TEXT,
    ADD COLUMN IF NOT EXISTS actor_kind TEXT;

ALTER TABLE channel_inbound_audit ALTER COLUMN drop_reason DROP NOT NULL;

-- A context generation remembers whether its initiator was admitted through
-- open access, so a debounce window re-armed after a crash does not attach the
-- installer's connected apps to a turn a stranger started.
ALTER TABLE channel_chat_context_generation
    ADD COLUMN IF NOT EXISTS open_access BOOLEAN NOT NULL DEFAULT FALSE;
