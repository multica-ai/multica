-- name: AddIssueSubscriber :execrows
-- Auto-subscribe path (creator / assignee / commenter / mentioned / autopilot /
-- delegated).
--
-- Two behaviors are load-bearing here:
--
--  1. A tombstoned row is NEVER resurrected. The WHERE on the DO UPDATE fails
--     for an opted-out row, which degrades to DO NOTHING — so unsubscribe still
--     sticks on a tree an agent keeps adding to (MUL-5483).
--
--  2. An ACTIVE 'delegated' row is upgraded when the user becomes directly
--     involved (assigned / mentioned / commented). Without this the reason
--     stays 'delegated' forever and someone who is now a real participant keeps
--     getting the reduced delivery tier.
--
-- Returns rows affected so the caller only broadcasts subscriber:added when an
-- active subscription actually changed. Publishing unconditionally made the
-- frontend insert a subscriber the DB had refused to write.
--
-- Every insert into issue_subscriber takes the FOR KEY SHARE lock on the issue
-- that the issue_subscriber.issue_id foreign key used to take (MUL-11573): a
-- subscription written while the issue is being deleted waits for the delete
-- and then writes nothing.
INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason)
SELECT $1, $2, $3, $4
WHERE EXISTS (SELECT 1 FROM issue WHERE issue.id = $1 FOR KEY SHARE)
ON CONFLICT (issue_id, user_type, user_id) DO UPDATE
SET reason = EXCLUDED.reason
WHERE issue_subscriber.unsubscribed_at IS NULL
  AND issue_subscriber.reason = 'delegated'
  AND EXCLUDED.reason <> 'delegated';

-- name: LockSubscriberWrites :exec
-- Transaction-scoped serialization boundary for (workspace, user) subscriber
-- state (MUL-5483 review round 7).
--
-- Three paths race over the same question — "should this user be an active
-- watcher?" — and each one is a check in one statement followed by a write in
-- another:
--
--   * the delegated rule: is the user a member / not opted out, then insert;
--   * subtree unsubscribe: tombstone the tree, which must cover children the
--     agent files a moment later;
--   * member revoke: delete the member row and their subscriptions.
--
-- Row locks cannot close this. The interleaving that breaks the escape hatch
-- inserts a subscriber for an issue that did not exist when the opt-out was
-- written, so there is no row to lock — a phantom, which under READ COMMITTED
-- needs an explicit lock object. Every path above takes THIS lock first, so
-- their lock ordering is identical and they cannot deadlock against each other.
--
-- Keyed on (workspace, user) rather than the issue: an opt-out is about a
-- person and a tree, and the tree's membership is exactly what is changing.
--
-- The key is derived from the UUID VALUE, not from however the caller happened
-- to spell it. ::uuid parses the input and the outer ::text renders PostgreSQL's
-- canonical lowercase form, so 'AB…' and 'ab…' — the same UUID everywhere else
-- in this file, and to every membership query — also produce the same lock.
-- Hashing the raw string instead let an uppercase request take a DIFFERENT lock
-- from the canonical holder, which silently reopened the very race this lock
-- exists to close. Casting at the DB boundary keeps that guarantee even if a
-- future caller forgets to canonicalize.
SELECT pg_advisory_xact_lock(
    hashtext((sqlc.arg(workspace_id)::uuid)::text),
    hashtext((sqlc.arg(user_id)::uuid)::text)
);

-- name: AddDelegatedSubscriber :execrows
-- The delegated rule's write (MUL-5483). Eligibility and insert are ONE
-- statement so they share a snapshot; callers must hold LockSubscriberWrites
-- for the same (workspace, user), which is what makes that snapshot stable.
--
-- Eligibility is two conditions the previous version checked in separate
-- round trips:
--
--   1. active_member — the originator must STILL be a workspace member.
--      originator_user_id is stamped when the task is queued and never
--      revisited, so a revoked member's still-running tasks would otherwise
--      keep filing ghost subscribers. FOR SHARE also blocks a concurrent
--      DELETE of that member row for the rest of this transaction, so the
--      check cannot go stale between here and the insert.
--
--   2. NOT EXISTS (...) — the ancestor opt-out walk from HasAncestorOptOut,
--      inlined for the same reason: a subtree tombstone committed between a
--      separate check and this insert would silently undo the user's opt-out
--      on every child the agent files next.
--
-- ON CONFLICT keeps AddIssueSubscriber's two rules: never resurrect a
-- tombstone, and upgrade an active 'delegated' row when the user becomes
-- directly involved.
-- UNION drops repeated rows, so a parent loop an older server stored still
-- ends the walk.
WITH RECURSIVE ancestors(node_id, parent_id, is_root) AS (
    SELECT root.id, root.parent_issue_id, true FROM issue root WHERE root.id = $1
    UNION
    SELECT i.id, i.parent_issue_id, false
    FROM issue i JOIN ancestors a ON i.id = a.parent_id
),
active_member AS (
    SELECT m.user_id FROM member m
    WHERE m.user_id = $2 AND m.workspace_id = $4
    FOR SHARE
)
INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason)
SELECT $1, 'member', am.user_id, $3
FROM active_member am
WHERE NOT EXISTS (
    SELECT 1
    FROM issue_subscriber s
    JOIN ancestors a ON a.node_id = s.issue_id
    WHERE s.user_type = 'member' AND s.user_id = $2
      AND s.unsubscribed_at IS NOT NULL
      AND (a.is_root OR s.opt_out_scope = 'subtree')
)
  AND EXISTS (SELECT 1 FROM issue WHERE issue.id = $1 FOR KEY SHARE)
ON CONFLICT (issue_id, user_type, user_id) DO UPDATE
SET reason = EXCLUDED.reason
WHERE issue_subscriber.unsubscribed_at IS NULL
  AND issue_subscriber.reason = 'delegated'
  AND EXCLUDED.reason <> 'delegated';

-- name: LockActiveMember :one
-- Re-assert workspace membership INSIDE a serialized transaction, holding the
-- row so a concurrent revoke cannot complete underneath the caller
-- (MUL-5483 review round 8).
--
-- The subtree-unsubscribe handler validates membership from its own MVCC
-- snapshot before it opens a transaction, which is only a statement about the
-- past. A revoke that commits in between clears the user's subscriptions and
-- deletes the member row, and the handler would then write a fresh tombstone
-- behind it — leaving an opt-out that outlives the membership and is inherited
-- if the person is ever re-invited.
SELECT id FROM member
WHERE user_id = $1 AND workspace_id = $2
FOR SHARE;

-- name: DeleteSubscriptionsByMember :exec
-- Drop a departing member's subscriptions across the workspace, in the same tx
-- as the member-row delete (MUL-5483 review round 7).
--
-- Same application-layer cleanup rule the surrounding revoke path already
-- applies to channel bindings and invocation grants: issue_subscriber carries
-- no FK, so nothing removes these implicitly. Without it a revoked member keeps
-- accruing inbox rows, and re-inviting them silently restores visibility of
-- every issue they used to watch.
--
-- A hard DELETE, not a tombstone: a tombstone means "this person chose to
-- leave this issue" and would suppress re-subscription if they rejoin, which
-- is not what a workspace revoke means.
DELETE FROM issue_subscriber s
USING issue i
WHERE s.issue_id = i.id
  AND i.workspace_id = $1
  AND s.user_type = 'member'
  AND s.user_id = $2;

-- name: SubscribeToIssueExplicitly :exec
-- Explicit user action (the Subscribe button). Unlike the rule-driven path this
-- CLEARS an existing opt-out tombstone and its scope: the user is overriding
-- their own earlier unsubscribe, which is the one thing that should bring them
-- back.
INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason)
SELECT $1, $2, $3, $4
WHERE EXISTS (SELECT 1 FROM issue WHERE issue.id = $1 FOR KEY SHARE)
ON CONFLICT (issue_id, user_type, user_id)
DO UPDATE SET unsubscribed_at = NULL, opt_out_scope = NULL, reason = EXCLUDED.reason;

-- name: RemoveIssueSubscriber :exec
-- Leave THIS issue only. Tombstone rather than delete, so auto-subscribe rules
-- can tell "never subscribed" (no row) from "chose to leave" (row with
-- unsubscribed_at). scope='issue' keeps the opt-out from reaching descendants:
-- future children of this issue are still allowed to subscribe the user.
--
-- A member watching the issue's project or its direct parent has no row on
-- this issue to retire, yet still hears about it, so an issue-scoped opt-out
-- is inserted for them with created_at = unsubscribed_at (so
-- UndoIssueUnsubscribe removes the synthetic row instead of creating a direct
-- child subscription). An existing tombstone is left as it is: a 'subtree'
-- opt-out must not be narrowed to 'issue'. Members with neither a row, a
-- project subscription, nor an active direct-parent subscription get nothing,
-- so leaving an issue you never watched does not block later auto-subscribes.
WITH retired AS (
    UPDATE issue_subscriber
    SET unsubscribed_at = now(), opt_out_scope = 'issue'
    WHERE issue_subscriber.issue_id = sqlc.arg(issue_id)
      AND issue_subscriber.user_type = sqlc.arg(user_type)
      AND issue_subscriber.user_id = sqlc.arg(user_id)
      AND issue_subscriber.unsubscribed_at IS NULL
    RETURNING issue_subscriber.issue_id
)
INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason, created_at, unsubscribed_at, opt_out_scope)
SELECT i.id, 'member', sqlc.arg(user_id), 'manual', now(), now(), 'issue'
FROM issue i
WHERE i.id = sqlc.arg(issue_id)
  AND sqlc.arg(user_type)::text = 'member'
  AND (
      EXISTS (
          SELECT 1 FROM project_subscriber ps
          WHERE ps.project_id = i.project_id
            AND ps.workspace_id = i.workspace_id
            AND ps.user_id = sqlc.arg(user_id)
      )
      OR EXISTS (
          SELECT 1 FROM issue_subscriber parent_sub
          WHERE parent_sub.issue_id = i.parent_issue_id
            AND parent_sub.user_type = 'member'
            AND parent_sub.user_id = sqlc.arg(user_id)
            AND parent_sub.unsubscribed_at IS NULL
      )
  )
  AND NOT EXISTS (SELECT 1 FROM retired)
  AND EXISTS (SELECT 1 FROM issue locked WHERE locked.id = sqlc.arg(issue_id) FOR KEY SHARE)
ON CONFLICT (issue_id, user_type, user_id) DO NOTHING;

-- name: UndoIssueUnsubscribe :one
-- Reverse an issue-scope opt-out, putting the subscription back exactly as it
-- was instead of subscribing again (which would rewrite the reason to manual
-- and lift the member out of the delegated and bystander tiers):
--
--   * a retired row keeps its reason (creator, commenter, delegated, ...), so
--     it is reactivated as it stands;
--   * a tombstone the opt-out itself inserted for a project or direct-parent
--     watcher has no direct subscription behind it, so it is deleted and the
--     project or parent covers the issue again. RemoveIssueSubscriber writes
--     such a row in one statement with created_at = unsubscribed_at; a retired
--     row was created before it was retired.
--
-- Subtree opt-outs are not undone here: they cover descendants and future
-- children, which one issue's row cannot restore.
WITH target AS (
    SELECT s.issue_id, s.user_type, s.user_id, s.created_at = s.unsubscribed_at AS synthetic
    FROM issue_subscriber s
    WHERE s.issue_id = sqlc.arg(issue_id)
      AND s.user_type = sqlc.arg(user_type)
      AND s.user_id = sqlc.arg(user_id)
      AND s.unsubscribed_at IS NOT NULL
      AND s.opt_out_scope = 'issue'
),
dropped AS (
    DELETE FROM issue_subscriber s
    USING target t
    WHERE t.synthetic
      AND s.issue_id = t.issue_id AND s.user_type = t.user_type AND s.user_id = t.user_id
    RETURNING s.issue_id
),
revived AS (
    UPDATE issue_subscriber s
    SET unsubscribed_at = NULL, opt_out_scope = NULL
    FROM target t
    WHERE NOT t.synthetic
      AND s.issue_id = t.issue_id AND s.user_type = t.user_type AND s.user_id = t.user_id
    RETURNING s.reason
)
SELECT
    COALESCE((SELECT reason FROM revived), '')::text AS revived_reason,
    EXISTS (SELECT 1 FROM dropped) AS dropped_opt_out;

-- name: UnsubscribeFromIssueSubtree :many
-- Leave an issue AND every descendant in one action. An agent-built tree is
-- the unit a user actually wants to stop watching; leaving 30 sub-issues one
-- at a time is not a real escape hatch.
--
-- The root gets an UPSERTED tombstone rather than a conditional UPDATE, because
-- "I don't want this tree" has to persist even when the user holds no
-- subscription on the root itself — otherwise the opt-out records nothing and
-- the next child the agent files re-subscribes them. That root tombstone is
-- also what covers FUTURE descendants: HasAncestorOptOut walks up to it and
-- honors it because its scope is 'subtree'.
--
-- Returns every issue id it actually tombstoned so the caller can broadcast one
-- subscriber:removed per issue; publishing only the root left other open tabs
-- showing a stale subscription on the children.
-- UNION drops repeated rows, so a parent loop an older server stored still
-- ends the walk.
WITH RECURSIVE subtree(node_id) AS (
    SELECT root.id FROM issue root WHERE root.id = $1
    UNION
    SELECT i.id FROM issue i JOIN subtree s ON i.parent_issue_id = s.node_id
),
retire_descendants AS (
    UPDATE issue_subscriber sub
    SET unsubscribed_at = now(), opt_out_scope = 'subtree'
    WHERE sub.issue_id IN (SELECT node_id FROM subtree WHERE node_id <> $1)
      AND sub.user_type = $2 AND sub.user_id = $3
      AND sub.unsubscribed_at IS NULL
    RETURNING sub.issue_id
),
retire_root AS (
    INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason, unsubscribed_at, opt_out_scope)
    SELECT $1, $2, $3, 'manual', now(), 'subtree'
    WHERE EXISTS (SELECT 1 FROM issue WHERE issue.id = $1 FOR KEY SHARE)
    ON CONFLICT (issue_id, user_type, user_id)
    DO UPDATE SET unsubscribed_at = now(), opt_out_scope = 'subtree'
    RETURNING issue_id
)
SELECT issue_id FROM retire_descendants
UNION ALL
SELECT issue_id FROM retire_root;

-- name: HasAncestorOptOut :one
-- True when the user has opted out in a way that should keep them off THIS
-- issue.
--
-- Two distinct cases, and the distinction is the whole point of opt_out_scope:
--
--   * a tombstone on this issue itself, at any scope — they left this issue;
--   * a 'subtree'-scoped tombstone on a STRICT ancestor — they left a tree this
--     issue belongs to, so a child created an hour later is still covered.
--
-- An 'issue'-scoped tombstone on an ancestor deliberately does NOT match: the
-- user declined that one issue, not everything the agent files beneath it.
-- UNION drops repeated rows, so a parent loop an older server stored still
-- ends the walk.
WITH RECURSIVE ancestors(node_id, parent_id, is_root) AS (
    SELECT root.id, root.parent_issue_id, true FROM issue root WHERE root.id = $1
    UNION
    SELECT i.id, i.parent_issue_id, false FROM issue i JOIN ancestors a ON i.id = a.parent_id
)
SELECT EXISTS(
    SELECT 1
    FROM issue_subscriber s
    JOIN ancestors a ON a.node_id = s.issue_id
    WHERE s.user_type = $2 AND s.user_id = $3
      AND s.unsubscribed_at IS NOT NULL
      AND (a.is_root OR s.opt_out_scope = 'subtree')
) AS opted_out;

-- name: ListIssueSubscribers :many
SELECT * FROM issue_subscriber
WHERE issue_id = $1 AND unsubscribed_at IS NULL
ORDER BY created_at;

-- name: ListParentSubscribersForChild :many
-- Active subscribers of parent_issue_id, excluding anyone who explicitly opted
-- out of child_issue_id (either 'issue' or 'subtree' scope).
SELECT s.* FROM issue_subscriber s
WHERE s.issue_id = sqlc.arg(parent_issue_id)
  AND s.unsubscribed_at IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM issue_subscriber opt
      WHERE opt.issue_id = sqlc.arg(child_issue_id)
        AND opt.user_type = s.user_type
        AND opt.user_id = s.user_id
        AND opt.unsubscribed_at IS NOT NULL
  )
ORDER BY s.created_at;

-- name: ListSubscribedIssueIDs :many
-- Every issue in the workspace the member actively subscribes to; opt-out
-- tombstones do not count.
SELECT s.issue_id
FROM issue_subscriber s
JOIN issue i ON i.id = s.issue_id
WHERE i.workspace_id = sqlc.arg(workspace_id)
  AND s.user_type = 'member'
  AND s.user_id = sqlc.arg(user_id)
  AND s.unsubscribed_at IS NULL
  -- MUL-8472: private projects the caller cannot see.
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])));

-- name: IsIssueSubscriber :one
SELECT EXISTS(
    SELECT 1 FROM issue_subscriber
    WHERE issue_id = $1 AND user_type = $2 AND user_id = $3
      AND unsubscribed_at IS NULL
) AS subscribed;

-- name: GetDelegatedSubscriptionFacts :one
-- Loads the two facts the delegated-subscriber rule needs about the run that
-- filed an issue: the human that run carried, and HOW the delegation chain the
-- run belongs to acquired that human (MUL-5483, MUL-7051). One walk, so one
-- round trip and one tenant guard rather than two.
--
-- WHY the second fact is needed. Attribution COPIES the originator across every
-- agent hop instead of chaining it (MUL-4302 §3.2), so originator_user_id alone
-- cannot say why a chain has a human: a member's own comment and an autopilot
-- trigger somebody armed months ago leave an identical value on every
-- descendant run. Until MUL-6951 the difference did not have to be read —
-- direct_human was the only root that left an originator at all, so "has an
-- originator" WAS "a human asked for this". An armed trigger now carries its
-- creator's authorization too, and that equivalence is what silently turned the
-- rule into "subscribe whoever armed the automation" (MUL-7051).
--
-- Only originator_source separates the two, and every hop relabels itself
-- 'delegation' / 'comment_source' — so it is the chain ROOT's label that has to
-- be read. delegated_from_task_id is the link back to the run a hop copied its
-- human from: follow it while the label is still a hop label and the walk lands
-- on the run that actually resolved the human.
--
-- Tenancy: every hop re-joins agent and re-checks workspace_id — the same guard
-- GetAgentTaskInWorkspace applies to a single task (MUL-4252) — so a foreign
-- delegated_from_task_id can never pull a row from another tenant. Both hops
-- carry it: the anchor's predicate is the one an issue pointing straight at a
-- foreign run exercises, the recursive one is what stops a local run from
-- claiming a parent outside the workspace.
--
-- The 32-hop stop is a REAL product limit, not just cycle protection (a run can
-- only reference an older run, so the lineage cannot cycle anyway): a chain
-- deeper than that reports the hop label it stopped on and its human is not
-- subscribed. Accepted deliberately — no observed chain comes close, and this
-- read is on the issue-create path — see DelegatedSubscriber for the contract
-- and what removing the limit would take.
--
-- A lineage truncated by a deleted ancestor, or by that limit, reports the hop
-- label it stopped on, never a root label, so the caller reads it as "not
-- proven" instead of assuming a human asked.
--
-- ISSUE WAKEUPS (MUL-11905, MUL-11718). A run started by a wakeup somebody
-- registered is labelled trigger_owner like an autopilot's, and its
-- delegated_from_task_id is the run that registered the wakeup, or NULL when a
-- member did it directly. A one-shot wakeup is the registering run waiting once
-- and then continuing, so it is a hop like any other. A recurring one keeps
-- pointing at the same run on every fire, so crossing it would subscribe whoever
-- asked for it to every issue the rule ever files: the walk stops there and
-- reports trigger_owner. context.wakeup_mode is the rule's mode when the run was
-- queued, because the rule can be edited afterwards; a run queued before the
-- mode was recorded counts as recurring.
-- through_all_wakeups crosses recurring wakeups too, for callers that ask who a
-- run is working for rather than who wants its issues. An agent that sets its
-- next wakeup every time it wakes adds a hop per wake, so hourly polling
-- outgrows 32 within two days; that walk stops at 1000 instead.
-- root_member_wakeup is true when the root is a wakeup a member registered. A
-- platform rule (child_done, blockers_done) also writes issue_wakeup evidence,
-- but its label comes from the issue's own provenance: on an autopilot's issue
-- that is a real trigger_owner, told apart only by context.wakeup_system.
WITH RECURSIVE lineage AS (
    SELECT atq.id, atq.originator_user_id, atq.originator_source, atq.delegated_from_task_id,
           (atq.originator_source = 'trigger_owner'
            AND atq.trigger_evidence_kind = 'issue_wakeup'
            AND atq.context->>'wakeup_system' IS NULL) AS registered_wakeup,
           atq.context->>'wakeup_mode' AS wakeup_mode,
           0 AS depth
    FROM agent_task_queue atq
    JOIN agent a ON a.id = atq.agent_id
    WHERE atq.id = sqlc.arg(origin_task_id) AND a.workspace_id = sqlc.arg(workspace_id)

    UNION ALL

    SELECT parent.id, parent.originator_user_id, parent.originator_source,
           parent.delegated_from_task_id,
           (parent.originator_source = 'trigger_owner'
            AND parent.trigger_evidence_kind = 'issue_wakeup'
            AND parent.context->>'wakeup_system' IS NULL),
           parent.context->>'wakeup_mode',
           child.depth + 1
    FROM lineage child
    JOIN agent_task_queue parent ON parent.id = child.delegated_from_task_id
    JOIN agent parent_agent ON parent_agent.id = parent.agent_id
    WHERE (child.originator_source IN ('delegation', 'comment_source')
           OR (child.registered_wakeup
               AND (child.wakeup_mode = 'once' OR sqlc.arg(through_all_wakeups)::bool)))
      AND parent_agent.workspace_id = sqlc.arg(workspace_id)
      AND child.depth < CASE WHEN sqlc.arg(through_all_wakeups)::bool THEN 1000 ELSE 32 END
),
chain_root AS (
    SELECT originator_source, registered_wakeup, delegated_from_task_id
    FROM lineage ORDER BY depth DESC LIMIT 1
)
SELECT origin.originator_user_id, chain_root.originator_source AS root_source,
       COALESCE(chain_root.registered_wakeup AND chain_root.delegated_from_task_id IS NULL, false)::bool AS root_member_wakeup
FROM lineage origin
CROSS JOIN chain_root
WHERE origin.depth = 0;
