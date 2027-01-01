ALTER TABLE comment_idempotency_receipt ADD COLUMN IF NOT EXISTS trigger_outcomes JSONB;
