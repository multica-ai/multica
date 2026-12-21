-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction
-- or share a multi-command migration file.
--
-- Backs mikamigration's independent residual-message drain pass
-- (WHERE message_kind IN ('onboarding_kickoff', 'onboarding_opening')).
-- Once legacy onboarding messages are drained, this partial index holds zero
-- entries so periodic post-cutover drain checks remain an instant empty-index
-- probe instead of scanning chat_message.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_message_legacy_onboarding
    ON chat_message (id)
    WHERE message_kind IN ('onboarding_kickoff', 'onboarding_opening');
