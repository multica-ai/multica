-- Non-destructive dispatch pause (PANT-1973). paused_at IS NOT NULL means the
-- agent claims no NEW tasks; queued rows stay queued and running tasks finish
-- normally. Unlike archived_at this never cancels work and never hides the
-- agent from listings.
ALTER TABLE agent ADD COLUMN paused_at TIMESTAMPTZ DEFAULT NULL;
ALTER TABLE agent ADD COLUMN paused_by UUID DEFAULT NULL REFERENCES "user"(id);