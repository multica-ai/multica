-- An explicit "start a fresh agent session" request attached to one comment.
-- Stored on the comment so background reconciliation and retries carry it, and
-- copied onto the accepted delivery obligation so a deferred or replayed
-- comment keeps its intent across handler restarts.
ALTER TABLE comment ADD COLUMN IF NOT EXISTS fresh_session BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE comment_delivery_obligation ADD COLUMN IF NOT EXISTS fresh_session BOOLEAN NOT NULL DEFAULT FALSE;
