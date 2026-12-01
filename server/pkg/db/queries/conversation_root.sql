-- name: ListConversationRootOwners :many
-- Preserve the newest non-null squad per agent, including terminal tasks.
-- A root folded into a queued task keeps its owner after the merge repoints
-- trigger_comment_id at the newer comment and moves the root into
-- coalesced_comment_ids (MUL-8416).
-- A delivered supplement establishes ownership even when the root did not
-- start a separate task. Pending or failed delivery does not establish it.
-- An issue wakeup anchored with --parent stores the root only as the thread its
-- run replies in, not as a request from it (#11890). That anchor role carries
-- through manual reruns and system retries of the wakeup (rerun_of_task_id /
-- retry_of_task_id), which keep the root as their trigger and can later fold it
-- into coalesced_comment_ids; none of those runs own the root. A comment such a
-- run did receive as a request still makes it the owner of that comment.
-- Routing does not need execution context, results, or other issue threads.
WITH RECURSIVE wakeup_anchored AS (
    SELECT w.id
    FROM agent_task_queue w
    WHERE w.issue_id = @issue_id
      AND w.trigger_comment_id = @trigger_comment_id
      AND w.trigger_evidence_kind = 'issue_wakeup'
  UNION
    SELECT d.id
    FROM agent_task_queue d
    JOIN wakeup_anchored a ON d.rerun_of_task_id = a.id OR d.retry_of_task_id = a.id
    WHERE d.issue_id = @issue_id
)
SELECT DISTINCT ON (agent_id) agent_id, squad_id
FROM agent_task_queue t
WHERE t.issue_id = @issue_id AND t.agent_id IS NOT NULL
  AND (((t.trigger_comment_id = @trigger_comment_id OR @trigger_comment_id = ANY(t.coalesced_comment_ids))
        AND t.id NOT IN (SELECT id FROM wakeup_anchored))
    OR EXISTS (
      SELECT 1 FROM task_supplement s
      WHERE s.task_id = t.id AND s.issue_id = t.issue_id
        AND s.comment_id = @trigger_comment_id AND s.status = 'delivered'
  ))
ORDER BY agent_id, (squad_id IS NOT NULL) DESC, created_at DESC, id DESC;
