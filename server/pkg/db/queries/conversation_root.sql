-- name: ListConversationRootOwners :many
-- Preserve the newest non-null squad per agent, including terminal tasks.
-- A root folded into a queued task keeps its owner after the merge repoints
-- trigger_comment_id at the newer comment and moves the root into
-- coalesced_comment_ids (MUL-8416).
-- A delivered supplement establishes ownership even when the root did not
-- start a separate task. Pending or failed delivery does not establish it.
-- An issue wakeup anchored with --parent stores the root only as the thread its
-- run replies in, not as a request from it (#11890). Manual reruns and system
-- retries of that wakeup keep the root as their trigger, and a comment merged
-- into them later folds it into coalesced_comment_ids, so a candidate is
-- dropped when it, or any task up its rerun_of / retry_of lineage, is a wakeup
-- anchored on this root. A comment such a run did receive as a request still
-- makes it the owner of that comment.
-- The lineage walk starts only from this root's candidates and climbs by
-- primary key, so the cost does not grow with the issue's other wakeups.
-- Routing does not need execution context, results, or other issue threads.
WITH RECURSIVE candidates AS (
    SELECT t.id, t.trigger_comment_id, t.trigger_evidence_kind, t.rerun_of_task_id, t.retry_of_task_id
    FROM agent_task_queue t
    WHERE t.issue_id = @issue_id AND t.agent_id IS NOT NULL
      AND (t.trigger_comment_id = @trigger_comment_id OR @trigger_comment_id = ANY(t.coalesced_comment_ids))
), ancestry AS (
    SELECT c.id AS candidate_id, p.rerun_of_task_id, p.retry_of_task_id, p.trigger_comment_id, p.trigger_evidence_kind
    FROM candidates c
    JOIN agent_task_queue p ON p.id = c.rerun_of_task_id OR p.id = c.retry_of_task_id
  UNION
    SELECT a.candidate_id, p.rerun_of_task_id, p.retry_of_task_id, p.trigger_comment_id, p.trigger_evidence_kind
    FROM ancestry a
    JOIN agent_task_queue p ON p.id = a.rerun_of_task_id OR p.id = a.retry_of_task_id
), wakeup_anchored AS (
    SELECT c.id
    FROM candidates c
    WHERE c.trigger_comment_id = @trigger_comment_id AND c.trigger_evidence_kind = 'issue_wakeup'
  UNION
    SELECT a.candidate_id
    FROM ancestry a
    WHERE a.trigger_comment_id = @trigger_comment_id AND a.trigger_evidence_kind = 'issue_wakeup'
)
-- A task's squad_id names its squad in either role, so the role travels with
-- it: a leader task continues as leader (squad_id), a same-squad worker task
-- as a member (member_squad_id). Only one column is set per row.
SELECT DISTINCT ON (agent_id) agent_id,
       CASE WHEN is_leader_task THEN squad_id END::uuid AS squad_id,
       CASE WHEN is_leader_task THEN NULL ELSE squad_id END::uuid AS member_squad_id
FROM agent_task_queue t
WHERE t.issue_id = @issue_id AND t.agent_id IS NOT NULL
  AND ((t.id IN (SELECT id FROM candidates) AND t.id NOT IN (SELECT id FROM wakeup_anchored))
    OR EXISTS (
      SELECT 1 FROM task_supplement s
      WHERE s.task_id = t.id AND s.issue_id = t.issue_id
        AND s.comment_id = @trigger_comment_id AND s.status = 'delivered'
  ))
ORDER BY agent_id, (squad_id IS NOT NULL) DESC, created_at DESC, id DESC;
