-- Smart runtime: preserve comment-level runtime routing picks ("Use my runtime"
-- or an explicit "Current task" continuation) across durable deferral and drain.
ALTER TABLE comment_delivery_obligation
    ADD COLUMN IF NOT EXISTS runtime_requester_user_id UUID,
    ADD COLUMN IF NOT EXISTS runtime_source_task_id UUID;
