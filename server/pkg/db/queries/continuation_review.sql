-- name: GetReviewWatchRule :one
SELECT * FROM issue_wakeup WHERE issue_id = @issue_id AND review_watch = @review_watch;

-- name: CreateReviewForwardRule :one
-- Two writers arming the same issue keep the first row; the loser re-points it,
-- the same shape CreateSystemWakeup uses. created_by is the reviewing agent's
-- owner: dispatch authorizes a rule through its creator and disables one whose
-- creator cannot invoke the agent, so a NULL creator would arm a rule that
-- switches itself off on its first dispatch.
INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode,
 event_types, filter_agent_id, max_fires, enabled, review_watch)
VALUES (@id, @workspace_id, @issue_id, @agent_id, @created_by, @instruction, 'event', 'continuous',
 @event_types, @filter_agent_id, @max_fires, @enabled, 'forward')
ON CONFLICT (issue_id) WHERE review_watch='forward' DO NOTHING
RETURNING *;

-- name: CreateReviewMirrorRule :one
INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode,
 event_types, filter_actor_type, filter_actor_id, max_fires, enabled, review_watch)
VALUES (@id, @workspace_id, @issue_id, @agent_id, @created_by, @instruction, 'event', 'continuous',
 @event_types, 'agent', @filter_actor_id, @max_fires, @enabled, 'mirror')
ON CONFLICT (issue_id) WHERE review_watch='mirror' DO NOTHING
RETURNING *;

-- name: FindCanonicalForwardRule :one
-- The pair's unique indexes only cover rows tagged review_watch, so a forward half
-- armed by hand (the shape the pre-tagging arming wave wrote) is invisible to them: a
-- re-assignment inserts a second forward rule next to it and the card ends up with two
-- watchers dispatching the same reviewer. This lookup finds the hand-armed half by
-- shape so arming adopts it instead of duplicating it.
-- Only a rule that already tracks this card's assignee — the one being armed or the one
-- this write replaced — is a candidate. Every other rule on the card is somebody else's
-- wakeup and is never touched.
SELECT * FROM issue_wakeup
WHERE issue_id = @issue_id AND review_watch IS NULL
  AND kind = 'event' AND mode = 'continuous'
  AND event_types @> ARRAY['task.completed','task.failed']::text[]
  AND agent_id = @agent_id
  AND filter_agent_id = ANY(@assignee_ids::uuid[])
ORDER BY created_at
LIMIT 1;

-- name: FindCanonicalMirrorRule :one
-- Same contract as the forward lookup, for the half that can go stale: a hand-armed
-- mirror is identified by "wakes an agent on this card when the reviewer comments" and
-- is still pointed at the assignee the card left. Re-pointing it is the reconciliation.
-- A mirror filtered to the reviewer for a different agent is not this card's half and
-- stays exactly as its owner wrote it.
SELECT * FROM issue_wakeup
WHERE issue_id = @issue_id AND review_watch IS NULL
  AND kind = 'event' AND mode = 'continuous'
  AND event_types @> ARRAY['comment.created']::text[]
  AND filter_actor_type = 'agent' AND filter_actor_id = @filter_actor_id
  AND agent_id = ANY(@agent_ids::uuid[])
ORDER BY created_at
LIMIT 1;

-- name: AdoptCanonicalForwardRule :one
-- An adopted row becomes the canonical half, so it carries the canonical shape: the tag,
-- the re-pointed filter, the reviewer brief, the pair's fire budget, and no expiry. A
-- rule the runaway guard paused stays paused — adopting it is not a way to clear that.
UPDATE issue_wakeup
SET review_watch = 'forward', created_by = @created_by, filter_agent_id = @filter_agent_id,
 instruction = @instruction, max_fires = @max_fires, expires_at = NULL,
 enabled = paused_reason IS NULL, updated_at = clock_timestamp()
WHERE id = @id
RETURNING *;

-- name: AdoptCanonicalMirrorRule :one
UPDATE issue_wakeup
SET review_watch = 'mirror', created_by = @created_by, agent_id = @agent_id,
 instruction = @instruction, max_fires = @max_fires, expires_at = NULL,
 enabled = paused_reason IS NULL, updated_at = clock_timestamp()
WHERE id = @id
RETURNING *;

-- name: UpdateReviewForwardRule :one
-- Re-assignment re-points the watcher instead of replacing it: the rule keeps its
-- fire count, its history and its identity, so a card moved to a different coder
-- is still watched by one forward rule rather than two. A rule a runaway guard
-- paused stays paused — moving the assignee is not a way to clear that.
UPDATE issue_wakeup
SET agent_id = @agent_id, created_by = @created_by, filter_agent_id = @filter_agent_id,
 instruction = @instruction, updated_at = clock_timestamp(),
 enabled = paused_reason IS NULL,
 disabled_at = CASE WHEN paused_reason IS NULL THEN NULL ELSE disabled_at END
WHERE issue_id = @issue_id AND review_watch = 'forward'
RETURNING *;

-- name: UpdateReviewMirrorRule :one
UPDATE issue_wakeup
SET agent_id = @agent_id, created_by = @created_by, filter_actor_id = @filter_actor_id,
 instruction = @instruction, updated_at = clock_timestamp(),
 enabled = paused_reason IS NULL,
 disabled_at = CASE WHEN paused_reason IS NULL THEN NULL ELSE disabled_at END
WHERE issue_id = @issue_id AND review_watch = 'mirror'
RETURNING *;

-- name: DeleteReviewWatchPair :execrows
-- An issue that no longer has an armable assignee (member, squad, unassigned,
-- archived, excluded, or the reviewer itself) keeps no watcher pair.
DELETE FROM issue_wakeup WHERE issue_id = @issue_id AND review_watch IS NOT NULL;

