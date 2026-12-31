-- name: ListIssueBlockers :many
-- The view is read once per issue (MUL-11540). Matched against the array, the
-- generic plan of a cached statement found the stage branch's issues by
-- scanning the workspace's whole idx_issue_workspace_position range. With one
-- issue id at a time, every branch looks the issue up by key. OFFSET 0 keeps
-- the planner from flattening the subquery into a join over every blocker and
-- sub-issue in the workspace; DISTINCT keeps ANY's handling of a repeated id.
-- A single issue reads through ListIssueBlockersForIssue instead.
SELECT b.issue_id,i.id,i.number,i.title,i.status,i.project_id,COALESCE(p.visibility='private',false)::boolean AS private,b.via,
 (i.status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=i.workspace_id AND s.key=i.status AND s.category IN ('done','closed'))) AS closed
FROM (SELECT DISTINCT unnest(sqlc.arg('issue_ids')::uuid[])) AS t(issue_id)
CROSS JOIN LATERAL (
 SELECT e.* FROM effective_issue_blocker e
 WHERE e.workspace_id = sqlc.arg('workspace_id') AND e.issue_id = t.issue_id
 OFFSET 0
) b
JOIN issue i ON i.id=b.blocker_issue_id AND i.workspace_id=sqlc.arg('workspace_id')
LEFT JOIN project p ON p.id=i.project_id AND p.workspace_id=sqlc.arg('workspace_id')
ORDER BY b.issue_id,b.via,i.number;

-- name: ListIssueBlockersForIssue :many
-- ListIssueBlockers for one issue. Through the array query, a cached statement
-- never reuses a generic plan for one id, because that plan prices the array at
-- ten ids, and planning the view on every call costs more than running it.
-- With a scalar id, the generic plan looks the issue up by key.
SELECT b.issue_id,i.id,i.number,i.title,i.status,i.project_id,COALESCE(p.visibility='private',false)::boolean AS private,b.via,
 (i.status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=i.workspace_id AND s.key=i.status AND s.category IN ('done','closed'))) AS closed
FROM effective_issue_blocker b JOIN issue i ON i.id=b.blocker_issue_id AND i.workspace_id=b.workspace_id
LEFT JOIN project p ON p.id=i.project_id AND p.workspace_id=i.workspace_id
WHERE b.workspace_id = sqlc.arg('workspace_id') AND b.issue_id = sqlc.arg('issue_id')
ORDER BY b.via,i.number;

-- name: ListIssueDependents :many
-- The reverse of ListIssueBlockers: the issues that wait on one issue.
SELECT i.id,i.number,i.title,i.status,i.project_id,COALESCE(p.visibility='private',false)::boolean AS private,b.via,
 (i.status IN ('done','cancelled') OR EXISTS(SELECT 1 FROM issue_status s WHERE s.workspace_id=i.workspace_id AND s.key=i.status AND s.category IN ('done','closed'))) AS closed
FROM effective_issue_blocker b JOIN issue i ON i.id=b.issue_id AND i.workspace_id=b.workspace_id
LEFT JOIN project p ON p.id=i.project_id AND p.workspace_id=i.workspace_id
WHERE b.workspace_id = sqlc.arg('workspace_id') AND b.blocker_issue_id = sqlc.arg('issue_id')
ORDER BY b.via,i.number;

-- name: HasOpenIssueBlockers :one
SELECT issue_has_open_blockers(sqlc.arg('workspace_id')::uuid,sqlc.arg('issue_id')::uuid)::boolean AS blocked;

-- name: GetIssueRunAdmission :one
SELECT triage_state,issue_has_open_blockers(workspace_id,id)::boolean AS blocked
FROM issue WHERE id = sqlc.arg('issue_id');

-- name: LockIssueBlockerTarget :one
-- Keep deletion from passing between reference validation and the edge write.
SELECT id FROM issue WHERE workspace_id = sqlc.arg('workspace_id') AND id = sqlc.arg('issue_id') FOR KEY SHARE;

-- name: LockIssueBlockerGraph :exec
-- Serializes changes to blockers, parents and stages in a workspace. Triggers
-- take the same lock, so take it before any issue row lock.
SELECT pg_advisory_xact_lock(hashtextextended('issue-blockers:' || sqlc.arg('workspace_id')::uuid::text,0));

-- name: AddIssueBlocker :exec
INSERT INTO issue_blocker(workspace_id,issue_id,blocker_issue_id,created_by_type,created_by_id)
VALUES(sqlc.arg('workspace_id'),sqlc.arg('issue_id'),sqlc.arg('blocker_issue_id'),sqlc.arg('created_by_type'),sqlc.arg('created_by_id'))
ON CONFLICT DO NOTHING;

-- name: RemoveIssueBlocker :exec
DELETE FROM issue_blocker WHERE workspace_id = sqlc.arg('workspace_id') AND issue_id = sqlc.arg('issue_id') AND blocker_issue_id = sqlc.arg('blocker_issue_id');

-- name: AcknowledgeIssueBlockerRelease :exec
-- Ordinary admission and dependency dispatch consume the same ready state.
-- Run in the transaction that inserted the task, before notifying its runtime.
WITH acknowledged AS (
 UPDATE issue_wakeup w
 SET condition_state='ready',next_fire_at=NULL,last_task_id=t.id,updated_at=clock_timestamp()
 FROM agent_task_queue t JOIN issue i ON i.id=t.issue_id
 WHERE t.id=sqlc.arg('task_id') AND w.issue_id=i.id AND w.workspace_id=i.workspace_id
 AND w.system_rule='blockers_done' AND w.enabled
 AND NOT COALESCE((SELECT s.parks_agent FROM issue_status s WHERE s.workspace_id = i.workspace_id AND s.key = i.status), i.status = 'backlog') AND i.triage_state IS NULL
 AND ((i.assignee_type='agent' AND i.assignee_id=t.agent_id)
   OR (i.assignee_type='squad' AND i.assignee_id=t.squad_id AND t.is_leader_task))
 AND NOT issue_has_open_blockers(i.workspace_id,i.id)
 RETURNING w.id,w.revision
)
UPDATE issue_wakeup_receipt r SET processed_at=clock_timestamp(),task_id=sqlc.arg('task_id')
FROM acknowledged a WHERE r.wakeup_id=a.id AND r.revision=a.revision AND r.processed_at IS NULL;

-- name: DismissIssueBlockerRelease :exec
-- The write that made the issue startable declined its run, which answers the
-- pending release. A later wait resets condition_state and releases again.
WITH dismissed AS (
 UPDATE issue_wakeup w
 SET condition_state='ready',next_fire_at=NULL,updated_at=clock_timestamp()
 FROM issue i
 WHERE i.id=sqlc.arg('issue_id') AND w.issue_id=i.id AND w.workspace_id=i.workspace_id
 AND w.system_rule='blockers_done' AND w.enabled
 AND NOT COALESCE((SELECT s.parks_agent FROM issue_status s WHERE s.workspace_id = i.workspace_id AND s.key = i.status), i.status = 'backlog') AND i.triage_state IS NULL
 AND NOT issue_has_open_blockers(i.workspace_id,i.id)
 RETURNING w.id,w.revision
)
UPDATE issue_wakeup_receipt r SET processed_at=clock_timestamp()
FROM dismissed d WHERE r.wakeup_id=d.id AND r.revision=d.revision AND r.processed_at IS NULL;
