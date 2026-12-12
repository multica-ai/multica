ALTER TABLE issue_wakeup
 DROP COLUMN IF EXISTS disabled_reason,
 DROP COLUMN IF EXISTS disabled_by_task_id,
 DROP COLUMN IF EXISTS disabled_by;
