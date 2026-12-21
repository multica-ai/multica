-- The idempotent pre-migration hook graduates legacy Mika agents (kind='user',
-- system_key='mika') into ordinary user agents in short primary-key batches
-- and normalizes legacy onboarding chat messages before this marker is recorded.
SELECT 1;
