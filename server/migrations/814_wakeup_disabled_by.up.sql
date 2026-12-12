-- Who turned an issue wakeup off and why (#12137). disabled_by is the person
-- the request ran as; disabled_by_task_id is the agent run that sent it, which
-- may be working on a different issue. Platform paths leave both NULL and
-- name themselves in disabled_reason. Rules turned off before this migration
-- keep all three NULL.
ALTER TABLE issue_wakeup
 ADD COLUMN IF NOT EXISTS disabled_by uuid,
 ADD COLUMN IF NOT EXISTS disabled_by_task_id uuid,
 ADD COLUMN IF NOT EXISTS disabled_reason text CHECK (disabled_reason IN ('manual','issue_closed','creator_left','platform_stopped','access_lost'));
