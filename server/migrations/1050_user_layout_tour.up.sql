-- When the user first saw the tour of the new layout, or finished onboarding
-- in it and so never needs one. NULL means the tour is still due.
SET LOCAL lock_timeout = '2s';
ALTER TABLE "user" ADD COLUMN IF NOT EXISTS layout_tour_seen_at TIMESTAMPTZ;
