ALTER TABLE comment_delivery_obligation
    DROP COLUMN IF EXISTS runtime_source_task_id,
    DROP COLUMN IF EXISTS runtime_requester_user_id;
