-- A heartbeat can continue while the daemon has stopped asking for work.
-- Leave existing rows unknown until the first authorized poll.
ALTER TABLE agent_runtime ADD COLUMN IF NOT EXISTS last_claim_at TIMESTAMPTZ;
