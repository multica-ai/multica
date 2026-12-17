-- Workspace deletion is application-owned. These statements form a fixed,
-- bottom-up deletion plan, and the database has no foreign key to fall back on
-- (MUL-11569): a table this plan misses keeps its rows.

-- name: SetWorkspaceTeardownMode :exec
-- The setting is transaction-local. Migration 242 makes only the three DELETE
-- dirty triggers skip their per-row work while this flag is on.
SELECT set_config('multica.workspace_teardown', 'on', true);

-- name: DeleteUnlockedWorkspaceUsageRollups :exec
-- Removes the workspace's hourly usage rollup rows without waiting on the
-- rollup. A rollup tick holds global advisory lock 4246 and the rows it is
-- recomputing for as long as the tick runs, which can be minutes, so the
-- teardown takes neither: rows a tick holds right now are skipped. Those rows,
-- and any a tick that overlapped this delete writes back after it commits, are
-- removed by the final workspace object purge pass
-- (DeleteWorkspaceUsageRollupLeftovers).
--
-- ctid is stable here: every row the subqueries return is locked FOR UPDATE by
-- this transaction until it commits.
WITH deleted_dirty AS (
    DELETE FROM task_usage_hourly_dirty
    WHERE ctid = ANY(ARRAY(
        SELECT dirty.ctid FROM task_usage_hourly_dirty dirty
        WHERE dirty.workspace_id = $1
        FOR UPDATE SKIP LOCKED
    ))
)
DELETE FROM task_usage_hourly
WHERE ctid = ANY(ARRAY(
    SELECT hourly.ctid FROM task_usage_hourly hourly
    WHERE hourly.workspace_id = $1
    FOR UPDATE SKIP LOCKED
));

-- name: LockWorkspaceTaskOwnerAgents :exec
-- The three LockWorkspaceTaskOwner* statements are a write fence, not a lookup —
-- they deliberately return nothing, so a workspace with a huge owner set costs
-- the API process no memory at all.
--
-- agent_task_queue has no workspace_id, so a task becomes this workspace's
-- problem through agent_id, issue_id or runtime_id — and inserting such a task
-- requires FOR KEY SHARE on the referenced owner row, which conflicts with
-- FOR UPDATE. Holding these locks for the rest of the teardown transaction
-- therefore blocks any enqueue (or reassignment) that would add a task to this
-- workspace after we have swept it, which row locks on the tasks alone cannot
-- do. Same technique the handler already uses on the workspace row to keep
-- CreateChatSession out of the delete window.
--
-- This fence is defence in depth, not the only guarantee: deleteWorkspaceTasks
-- re-verifies every owner after sweeping it and fails closed if tasks keep
-- appearing, so teardown does not silently leak rows even if the fence is ever
-- weakened (for example by a task writer that skips lock_task_owner_rows).
SELECT 1 FROM agent WHERE agent.workspace_id = $1 FOR UPDATE;

-- name: LockWorkspaceTaskOwnerIssues :exec
SELECT 1 FROM issue WHERE issue.workspace_id = $1 FOR UPDATE;

-- name: LockWorkspaceTaskOwnerRuntimes :exec
SELECT 1 FROM agent_runtime WHERE agent_runtime.workspace_id = $1 FOR UPDATE;

-- name: ListWorkspaceAgentIDFirstPage :many
-- First page of the same walk. Split from the keyset query rather than seeded
-- with the all-zero uuid, because that value is itself a valid uuid: a row whose
-- id happened to be all zeros would be skipped forever by `id > $2`.
SELECT id FROM agent
WHERE agent.workspace_id = $1
ORDER BY id
LIMIT $2;

-- name: ListWorkspaceAgentIDPage :many
-- Owner enumeration in bounded, keyset-paged chunks. The rows are already locked
-- by LockWorkspaceTaskOwnerAgents above; this only walks them.
--
-- Keyset on id, not on a natural key: the cursor column must be immutable, and
-- renaming an agent mid-teardown would otherwise let it sort behind the cursor
-- and escape the sweep. Uses idx_agent_workspace_id_keyset (migration 281), which
-- exists so this page does not sort the whole owner set.
SELECT id FROM agent
WHERE agent.workspace_id = $1 AND id > $2
ORDER BY id
LIMIT $3;

-- name: ListWorkspaceIssueIDFirstPage :many
-- First page of the same walk. Split from the keyset query rather than seeded
-- with the all-zero uuid, because that value is itself a valid uuid: a row whose
-- id happened to be all zeros would be skipped forever by `id > $2`.
SELECT id FROM issue
WHERE issue.workspace_id = $1
ORDER BY id
LIMIT $2;

-- name: ListWorkspaceIssueIDPage :many
-- Uses idx_issue_workspace_id_keyset (migration 282).
SELECT id FROM issue
WHERE issue.workspace_id = $1 AND id > $2
ORDER BY id
LIMIT $3;

-- name: ListWorkspaceRuntimeIDFirstPage :many
-- First page of the same walk. Split from the keyset query rather than seeded
-- with the all-zero uuid, because that value is itself a valid uuid: a row whose
-- id happened to be all zeros would be skipped forever by `id > $2`.
SELECT id FROM agent_runtime
WHERE agent_runtime.workspace_id = $1
ORDER BY id
LIMIT $2;

-- name: ListWorkspaceRuntimeIDPage :many
-- Uses idx_agent_runtime_workspace_id_keyset (migration 283).
SELECT id FROM agent_runtime
WHERE agent_runtime.workspace_id = $1 AND id > $2
ORDER BY id
LIMIT $3;

-- name: ListTaskIDsByAgentFirstPage :many
-- First page of the same walk; see ListWorkspaceAgentIDFirstPage for why this is
-- a separate query rather than a zero-uuid cursor, and ListTaskIDsByAgentPage for
-- the single-key / keyset / FOR UPDATE rationale.
SELECT id FROM agent_task_queue
WHERE agent_id = $1
ORDER BY id
LIMIT $2
FOR UPDATE;

-- name: ListTaskIDsByAgentPage :many
-- One owner key per call, one keyset-paged chunk per call.
--
-- Single-key equality is deliberate. All three ownership paths must stay (nothing
-- enforces that a task's agent/runtime/issue share a workspace), but expressing
-- them as `OR agent_id IN (subquery) OR …` — or as a UNION of joins, or as
-- `= ANY($1::uuid[])` over a whole workspace's agents — makes the planner
-- estimate a proportional share of the global table and fall back to a Seq Scan
-- on agent_task_queue. A single-key equality is the only form whose row estimate
-- stays small enough to be index-driven regardless of how the workspace's tasks
-- are distributed (MUL-5999).
--
-- `id > $2 ORDER BY id LIMIT $3` against idx_agent_task_queue_agent_id_keyset
-- (migration 278) bounds the SCAN, not just the result: each page is an index
-- range scan that starts where the previous one stopped. Bounding only the result
-- — `ORDER BY id LIMIT n` against the (agent_id, status) index — puts a Sort over
-- the agent's entire task set in front of every page, so a busy agent costs
-- roughly O(N² / page) for the sweep.
--
-- FOR UPDATE is load-bearing for correctness, not throughput. It locks the rows
-- this page is about to delete, and under READ COMMITTED PostgreSQL re-checks the
-- WHERE clause after acquiring each lock: a task a concurrent committed UPDATE
-- has already moved to another owner no longer matches and is skipped, and one we
-- did lock cannot be moved away before we delete it.
SELECT id FROM agent_task_queue
WHERE agent_id = $1 AND id > $2
ORDER BY id
LIMIT $3
FOR UPDATE;

-- name: ListIssueOwnersWithTasks :many
-- Screen a bounded, already-fenced owner page on the server. The lateral
-- limit keeps each probe a single issue_id lookup instead of estimating a
-- join over all tasks. This is a hint only: the sweep still rechecks and locks
-- tasks before deletion, so a task that moved away is never deleted here.
SELECT owner.id::uuid AS id
FROM unnest(@issue_ids::uuid[]) AS owner(id)
CROSS JOIN LATERAL (
    SELECT 1 FROM agent_task_queue WHERE issue_id = owner.id LIMIT 1
) AS task
ORDER BY owner.id;

-- name: ListTaskIDsByIssueFirstPage :many
-- First page of the same walk; see ListWorkspaceAgentIDFirstPage for why this is
-- a separate query rather than a zero-uuid cursor, and ListTaskIDsByAgentPage for
-- the single-key / keyset / FOR UPDATE rationale.
SELECT id FROM agent_task_queue
WHERE issue_id = $1
ORDER BY id
LIMIT $2
FOR UPDATE;

-- name: ListTaskIDsByIssuePage :many
-- Uses idx_agent_task_queue_issue_id_keyset (migration 279). See
-- ListTaskIDsByAgentPage for the single-key / keyset / FOR UPDATE rationale.
SELECT id FROM agent_task_queue
WHERE issue_id = $1 AND id > $2
ORDER BY id
LIMIT $3
FOR UPDATE;

-- name: ListTaskIDsByRuntimeFirstPage :many
-- First page of the same walk; see ListWorkspaceAgentIDFirstPage for why this is
-- a separate query rather than a zero-uuid cursor, and ListTaskIDsByAgentPage for
-- the single-key / keyset / FOR UPDATE rationale.
SELECT id FROM agent_task_queue
WHERE runtime_id = $1
ORDER BY id
LIMIT $2
FOR UPDATE;

-- name: ListTaskIDsByRuntimePage :many
-- Uses idx_agent_task_queue_runtime_id (migration 273, (runtime_id, id)); before
-- it every runtime_id index was partial, so this path had none at all. See
-- ListTaskIDsByAgentPage for the single-key / keyset / FOR UPDATE rationale.
SELECT id FROM agent_task_queue
WHERE runtime_id = $1 AND id > $2
ORDER BY id
LIMIT $3
FOR UPDATE;

-- name: DetachTaskBatchReferences :exec
-- Break inbound references to a task batch before deleting it: what the
-- dropped parent_task_id and autopilot_run.task_id foreign keys did with ON
-- DELETE SET NULL (MUL-11577). A retry outside the batch and a run keep their
-- history without the task. Both referencing columns are indexed
-- (idx_agent_task_queue_parent from migration 055, idx_autopilot_run_task_id
-- from migration 277) so this stays a per-batch index scan.
--
-- Kept separate from DeleteTaskBatch: a task can be both a member of the batch
-- and the parent of another member, and updating plus deleting the same row
-- inside one statement is not well defined.
WITH detached_runs AS (
    UPDATE autopilot_run
    SET task_id = NULL
    WHERE task_id = ANY(@task_ids::uuid[])
)
UPDATE agent_task_queue
SET parent_task_id = NULL
WHERE parent_task_id = ANY(@task_ids::uuid[]);

-- name: DeleteTaskBatch :exec
-- Deletes one bounded batch of tasks together with everything that hangs off
-- them, every arm keyed by task_id against an existing index, then the task rows
-- by primary key. No foreign key cascades from the task (MUL-11577): this
-- statement is what removes the rows.
WITH
batch AS MATERIALIZED (
    SELECT id FROM unnest(@task_ids::uuid[]) AS t(id)
),
deleted_task_usage AS (
    DELETE FROM task_usage WHERE task_id IN (SELECT id FROM batch)
),
deleted_task_messages AS (
    DELETE FROM task_message WHERE task_id IN (SELECT id FROM batch)
),
deleted_task_tokens AS (
    DELETE FROM task_token WHERE task_id IN (SELECT id FROM batch)
),
deleted_task_supplements AS (
    DELETE FROM task_supplement WHERE task_id IN (SELECT id FROM batch)
),
deleted_task_supplement_capabilities AS (
    DELETE FROM task_supplement_capability WHERE task_id IN (SELECT id FROM batch)
),
deleted_channel_outbound_cards AS (
    DELETE FROM channel_outbound_card_message WHERE task_id IN (SELECT id FROM batch)
),
deleted_lark_outbound_cards AS (
    DELETE FROM lark_outbound_card_message WHERE task_id IN (SELECT id FROM batch)
),
deleted_channel_task_deliveries AS (
    DELETE FROM channel_task_delivery WHERE task_id IN (SELECT id FROM batch)
),
deleted_draft_restores AS (
    DELETE FROM chat_draft_restore WHERE task_id IN (SELECT id FROM batch)
),
deleted_task_context_receipts AS (
    DELETE FROM task_context_receipt WHERE task_id IN (SELECT id FROM batch)
)
DELETE FROM agent_task_queue WHERE id IN (SELECT id FROM batch);

-- name: DeleteWorkspaceIssueFeedBatch :exec
-- One page of the workspace's issue activity and inbox rows. Both tables are
-- leaves — nothing references their rows — so a page can go on its own, and
-- each uses its issue_id index; neither has one on workspace_id. It runs over
-- every issue before the teardown transaction (see purgeWorkspaceBulkData),
-- which does the bulk of the work in short transactions, and again inside it
-- (deleteWorkspaceIssueLeaves) for rows written in between. Rows without an
-- issue are left to DeleteWorkspaceLeafData.
WITH deleted_activity AS (
    DELETE FROM activity_log
    WHERE activity_log.issue_id = ANY(@issue_ids::uuid[])
      AND activity_log.workspace_id = @workspace_id
)
DELETE FROM inbox_item
WHERE inbox_item.issue_id = ANY(@issue_ids::uuid[])
  AND inbox_item.workspace_id = @workspace_id;

-- name: DeleteWorkspaceIssueReactionBatch :exec
-- One page of the issue and comment reactions on the workspace's issues,
-- through their issue_id and comment_id indexes: neither table has one on
-- workspace_id, and deleting by it read each table in full (MUL-11574).
--
-- Only inside the teardown transaction (deleteWorkspaceIssueLeaves). Deleting
-- a reaction fires capture_reaction_wakeup, which writes a reaction.removed
-- receipt for any event wakeup on the issue; DeleteWorkspaceIssueRoots deletes
-- those receipts later in the same transaction, so none is ever committed.
WITH deleted_issue_reactions AS (
    DELETE FROM issue_reaction
    WHERE issue_reaction.issue_id = ANY(@issue_ids::uuid[])
      AND issue_reaction.workspace_id = @workspace_id
)
DELETE FROM comment_reaction
WHERE comment_reaction.comment_id IN (
    SELECT comment.id FROM comment WHERE comment.issue_id = ANY(@issue_ids::uuid[])
)
  AND comment_reaction.workspace_id = @workspace_id;

-- name: DeleteTaskTokensByAgent :exec
-- The third explicit task_token path. workspace_id (in DeleteWorkspaceLeafData)
-- and task_id (in DeleteTaskBatch) do not cover a token whose own workspace_id
-- points at a neighbour while its agent lives here, and no agent_id cascade
-- removes it (MUL-11577). Uses idx_task_token_agent_id
-- (migration 275); one agent key per call for the same planner reason as
-- ListTaskIDsByAgentBatch.
DELETE FROM task_token WHERE agent_id = $1;

-- name: DeleteWorkspaceLeafData :exec
-- Everything task-keyed moved to DeleteTaskBatch, which runs in bounded batches
-- before this step; what is left is keyed by the workspace or by one of the
-- workspace-scoped id sets below.
WITH
ws_agents AS MATERIALIZED (
    SELECT id FROM agent WHERE workspace_id = $1
),
ws_issues AS MATERIALIZED (
    SELECT id FROM issue WHERE workspace_id = $1
),
ws_labels AS MATERIALIZED (
    SELECT id FROM issue_label WHERE workspace_id = $1
),
ws_skills AS MATERIALIZED (
    SELECT id FROM skill WHERE workspace_id = $1
),
ws_squads AS MATERIALIZED (
    SELECT id FROM squad WHERE workspace_id = $1
),
ws_sessions AS MATERIALIZED (
    SELECT id FROM chat_session WHERE workspace_id = $1
),
ws_autopilots AS MATERIALIZED (
    SELECT id FROM autopilot WHERE workspace_id = $1
),
ws_github_prs AS MATERIALIZED (
    SELECT id FROM github_pull_request WHERE workspace_id = $1
),
ws_vcs_prs AS MATERIALIZED (
    SELECT id FROM vcs_pull_request WHERE workspace_id = $1
),
ws_vcs_connections AS MATERIALIZED (
    SELECT id FROM vcs_connection WHERE workspace_id = $1
),
ws_channel_installations AS MATERIALIZED (
    SELECT id FROM channel_installation WHERE workspace_id = $1
),
ws_lark_installations AS MATERIALIZED (
    SELECT id FROM lark_installation WHERE workspace_id = $1
),
-- One of three explicit task_token paths. This is the workspace-keyed one;
-- DeleteTaskBatch covers task_id and DeleteTaskTokensByAgent covers agent_id, so
-- a token whose workspace_id points at a neighbour while its task or agent lives
-- here is still removed by this teardown. The former single statement combined
-- all three with OR, which cost a full scan of task_token (MUL-5999); split,
-- each path is an index scan.
deleted_task_tokens AS (
    DELETE FROM task_token
    WHERE workspace_id = $1
),
deleted_orphan_task_supplements AS (
    DELETE FROM task_supplement WHERE workspace_id = $1
),
deleted_orphan_task_supplement_capabilities AS (
    DELETE FROM task_supplement_capability WHERE workspace_id = $1
),
deleted_orphan_task_context_receipts AS (
    DELETE FROM task_context_receipt WHERE workspace_id = $1
),
deleted_attachments AS (
    DELETE FROM attachment WHERE workspace_id = $1
),
deleted_channel_outbound_cards AS (
    DELETE FROM channel_outbound_card_message
    WHERE chat_session_id IN (SELECT id FROM ws_sessions)
),
deleted_lark_outbound_cards AS (
    DELETE FROM lark_outbound_card_message
    WHERE chat_session_id IN (SELECT id FROM ws_sessions)
),
deleted_chat_submission_receipts AS (
    DELETE FROM chat_submission_receipt WHERE chat_submission_receipt.workspace_id = $1
),
deleted_draft_restores AS (
    DELETE FROM chat_draft_restore
    WHERE chat_session_id IN (SELECT id FROM ws_sessions)
),
-- = ANY(ARRAY(...)) probes the primary key once per session of this workspace.
-- With IN, a generic plan that expects a large session set hashes it and reads
-- every workspace's rows instead (MUL-11712).
deleted_chat_session_agent_states AS (
    DELETE FROM chat_session_agent_state
    WHERE chat_session_id = ANY(ARRAY(SELECT id FROM ws_sessions))
),
deleted_chat_wakeups AS (
    DELETE FROM chat_wakeup WHERE workspace_id = $1
),
-- chat_topic and its note tables have no foreign keys either. The note tables
-- carry no workspace_id, so they are matched through this workspace's topics,
-- which every CTE here still sees.
deleted_chat_topic_note_revisions AS (
    DELETE FROM chat_topic_note_revision
    WHERE topic_id IN (SELECT id FROM chat_topic WHERE chat_session_id IN (SELECT id FROM ws_sessions))
),
deleted_chat_topic_notes AS (
    DELETE FROM chat_topic_note
    WHERE topic_id IN (SELECT id FROM chat_topic WHERE chat_session_id IN (SELECT id FROM ws_sessions))
),
deleted_chat_topics AS (
    DELETE FROM chat_topic WHERE chat_session_id IN (SELECT id FROM ws_sessions)
),
-- Same no-FK chore as chat_draft_restore above. Matched on workspace_id rather
-- than the session set because that column exists precisely so this statement
-- does not have to join through chat_session, which it deletes in this same CTE.
deleted_agent_builder_drafts AS (
    DELETE FROM agent_builder_draft WHERE workspace_id = $1
),
deleted_comment_idempotency_receipts AS (
    DELETE FROM comment_idempotency_receipt WHERE comment_idempotency_receipt.workspace_id = $1
),
deleted_comment_delivery_obligations AS (
    DELETE FROM comment_delivery_obligation WHERE workspace_id = $1
),
-- Issue and comment reactions, and activity on an issue, were deleted page by
-- page (deleteWorkspaceIssueLeaves). What is left is activity with no issue: the
-- agent environment audit rows. idx_activity_log_unlinked_workspace (migration
-- 963) indexes exactly those rows by workspace; the issue_id IS NULL entries of
-- idx_activity_log_issue_keyset hold every workspace's (MUL-11712).
deleted_unlinked_activity AS (
    DELETE FROM activity_log WHERE workspace_id = $1 AND issue_id IS NULL
),
deleted_inbox AS (
    DELETE FROM inbox_item WHERE workspace_id = $1
),
deleted_issue_blockers AS (
 DELETE FROM issue_blocker WHERE workspace_id=$1
),
deleted_issue_dependencies AS (
    DELETE FROM issue_dependency
    WHERE issue_id IN (SELECT id FROM ws_issues)
       OR depends_on_issue_id IN (SELECT id FROM ws_issues)
),
deleted_issue_subscribers AS (
    DELETE FROM issue_subscriber
    WHERE issue_id IN (SELECT id FROM ws_issues)
),
deleted_issue_labels AS (
    DELETE FROM issue_to_label
    WHERE issue_id IN (SELECT id FROM ws_issues)
       OR label_id IN (SELECT id FROM ws_labels)
),
deleted_agent_labels AS (
    DELETE FROM agent_to_label
    WHERE agent_id IN (SELECT id FROM ws_agents)
       OR label_id IN (SELECT id FROM ws_labels)
),
deleted_skill_labels AS (
    DELETE FROM skill_to_label
    WHERE skill_id IN (SELECT id FROM ws_skills)
       OR label_id IN (SELECT id FROM ws_labels)
),
deleted_issue_github_links AS (
    DELETE FROM issue_pull_request
    WHERE issue_id IN (SELECT id FROM ws_issues)
       OR pull_request_id IN (SELECT id FROM ws_github_prs)
),
deleted_issue_vcs_links AS (
    DELETE FROM issue_vcs_pull_request
    WHERE issue_id IN (SELECT id FROM ws_issues)
       OR pull_request_id IN (SELECT id FROM ws_vcs_prs)
),
deleted_issue_pr_automation AS (
    DELETE FROM issue_pr_automation WHERE workspace_id = $1
),
deleted_issue_pr_exclusions AS (
    DELETE FROM issue_pull_request_exclusion WHERE workspace_id = $1
),
deleted_agent_invocation_targets AS (
    DELETE FROM agent_invocation_target
    WHERE agent_id IN (SELECT id FROM ws_agents)
),
deleted_agent_skills AS (
    DELETE FROM agent_skill
    WHERE agent_id IN (SELECT id FROM ws_agents)
       OR skill_id IN (SELECT id FROM ws_skills)
),
deleted_skill_files AS (
    DELETE FROM skill_file
    WHERE skill_id IN (SELECT id FROM ws_skills)
),
deleted_daemon_connections AS (
    DELETE FROM daemon_connection
    WHERE agent_id IN (SELECT id FROM ws_agents)
),
deleted_squad_members AS (
    DELETE FROM squad_member
    WHERE squad_id IN (SELECT id FROM ws_squads)
),
deleted_project_resources AS (
    DELETE FROM project_resource WHERE workspace_id = $1
),
deleted_autopilot_collaborators AS (
    DELETE FROM autopilot_collaborator
    WHERE autopilot_id IN (SELECT id FROM ws_autopilots)
),
deleted_autopilot_subscribers AS (
    DELETE FROM autopilot_subscriber
    WHERE autopilot_id IN (SELECT id FROM ws_autopilots)
),
-- Through the autopilot: webhook_delivery has no index on workspace_id, and
-- every delivery belongs to one of the workspace's autopilots.
deleted_webhook_deliveries AS (
    DELETE FROM webhook_delivery
    WHERE autopilot_id IN (SELECT id FROM ws_autopilots)
),
deleted_github_check_runs AS (
    DELETE FROM github_pull_request_check_run
    WHERE pr_id IN (SELECT id FROM ws_github_prs)
),
deleted_github_check_suites AS (
    DELETE FROM github_pull_request_check_suite
    WHERE pr_id IN (SELECT id FROM ws_github_prs)
),
deleted_pending_github_suites AS (
    DELETE FROM github_pending_check_suite WHERE workspace_id = $1
),
deleted_channel_task_deliveries AS (
    DELETE FROM channel_task_delivery
    WHERE installation_id IN (SELECT id FROM ws_channel_installations)
),
deleted_channel_outbound_messages AS (
    DELETE FROM channel_outbound_message
    WHERE installation_id IN (SELECT id FROM ws_channel_installations)
),
deleted_channel_reply_deliveries AS (
    DELETE FROM channel_reply_delivery
    WHERE installation_id IN (SELECT id FROM ws_channel_installations)
),
deleted_channel_chat_contexts AS (
    DELETE FROM channel_chat_context_generation
    WHERE chat_session_id IN (SELECT id FROM ws_sessions)
),
deleted_vcs_commit_statuses AS (
    DELETE FROM vcs_commit_status
    WHERE connection_id IN (SELECT id FROM ws_vcs_connections)
),
deleted_channel_chat_bindings AS (
    DELETE FROM channel_chat_session_binding
    WHERE installation_id IN (SELECT id FROM ws_channel_installations)
       OR chat_session_id IN (SELECT id FROM ws_sessions)
),
deleted_dingtalk_group_routes AS (
    DELETE FROM dingtalk_group_route WHERE workspace_id = $1
),
deleted_channel_inbound_dedup AS (
    DELETE FROM channel_inbound_message_dedup
    WHERE installation_id IN (SELECT id FROM ws_channel_installations)
),
deleted_channel_inbound_audit AS (
    DELETE FROM channel_inbound_audit
    WHERE installation_id IN (SELECT id FROM ws_channel_installations)
),
deleted_channel_user_bindings AS (
    DELETE FROM channel_user_binding WHERE workspace_id = $1
),
deleted_channel_binding_tokens AS (
    DELETE FROM channel_binding_token WHERE workspace_id = $1
),
deleted_wecom_install_sessions AS (
    DELETE FROM wecom_install_session WHERE workspace_id = $1
),
deleted_weixin_login_sessions AS (
    DELETE FROM weixin_login_session WHERE workspace_id = $1
),
deleted_weixin_account_states AS (
    DELETE FROM weixin_account_state
    WHERE installation_id IN (SELECT id FROM ws_channel_installations)
),
deleted_workspace_composio_connections AS (
    DELETE FROM workspace_composio_connection WHERE workspace_id = $1
),
deleted_remote_app_connections AS (
    DELETE FROM remote_app_connection
    WHERE (scope = 'team' AND owner_id = $1) OR workspace_id = $1
),
deleted_lark_app_connections AS (
    DELETE FROM lark_app_connection
    WHERE (scope = 'team' AND owner_id = $1) OR workspace_id = $1
),
deleted_personal_composio_connections AS (
    DELETE FROM user_composio_connection WHERE workspace_id = $1
),
deleted_agent_apps AS (
    DELETE FROM agent_app WHERE workspace_id = $1
),
deleted_app_action_rules AS (
    DELETE FROM app_action_rule WHERE workspace_id = $1
),
deleted_app_action_requests AS (
    DELETE FROM app_action_request WHERE workspace_id = $1
),
deleted_app_tool_calls AS (
    DELETE FROM app_tool_call WHERE workspace_id = $1
),
deleted_issue_environments AS (
    DELETE FROM issue_environment WHERE workspace_id = $1
),
deleted_issue_environment_commands AS (
    DELETE FROM issue_environment_command WHERE workspace_id = $1
),
deleted_issue_environment_configs AS (
    DELETE FROM issue_environment_config WHERE workspace_id = $1
),
deleted_workspace_app_settings AS (
    DELETE FROM workspace_app_setting WHERE workspace_id = $1
),
deleted_app_tool_class_overrides AS (
    DELETE FROM app_tool_class_override WHERE workspace_id = $1
),
deleted_lark_chat_bindings AS (
    DELETE FROM lark_chat_session_binding
    WHERE installation_id IN (SELECT id FROM ws_lark_installations)
       OR chat_session_id IN (SELECT id FROM ws_sessions)
),
deleted_lark_inbound_dedup AS (
    DELETE FROM lark_inbound_message_dedup
    WHERE installation_id IN (SELECT id FROM ws_lark_installations)
),
deleted_lark_inbound_audit AS (
    DELETE FROM lark_inbound_audit
    WHERE installation_id IN (SELECT id FROM ws_lark_installations)
),
deleted_lark_user_bindings AS (
    DELETE FROM lark_user_binding WHERE workspace_id = $1
),
-- Through the installation, for the same reason as webhook_delivery above.
deleted_lark_binding_tokens AS (
    DELETE FROM lark_binding_token
    WHERE installation_id IN (SELECT id FROM ws_lark_installations)
)
-- Keep the two-system cleanup ledger until object storage has been settled.
-- Moving every row out of pending also prevents a concurrent media bind from
-- attaching an object after the workspace teardown commits. The reconciler
-- performs the idempotent object delete and clears the row afterwards.
UPDATE channel_media_pending_object
SET state = CASE
        WHEN state = 'tombstoned' THEN 'tombstoned'
        ELSE 'deleting'
    END,
    lease_token = NULL,
    lease_expires_at = NULL,
    next_attempt_at = now(),
    last_error = NULL
WHERE channel_media_pending_object.workspace_id = $1;

-- name: DeleteWorkspaceChatMessages :exec
DELETE FROM chat_message
WHERE chat_session_id IN (
    SELECT id FROM chat_session WHERE chat_session.workspace_id = $1
);

-- name: DeleteWorkspaceCommunicationRoots :exec
WITH
deleted_sessions AS (
    DELETE FROM chat_session WHERE chat_session.workspace_id = $1
),
deleted_dingtalk_group_presence AS (
    DELETE FROM dingtalk_group_presence WHERE workspace_id = $1
),
deleted_dingtalk_bot_identity AS (
    DELETE FROM dingtalk_bot_identity WHERE workspace_id = $1
),
deleted_channel_installations AS (
    DELETE FROM channel_installation
    WHERE channel_installation.workspace_id = $1
)
DELETE FROM lark_installation WHERE lark_installation.workspace_id = $1;

-- name: DeleteWorkspaceComments :exec
DELETE FROM comment WHERE comment.workspace_id = $1;

-- name: DeleteWorkspaceIssueRoots :exec
WITH deleted_wakeup_receipts AS (
 DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN (SELECT id FROM issue_wakeup WHERE workspace_id=$1)
), deleted_wakeups AS (
 DELETE FROM issue_wakeup WHERE workspace_id=$1
),
deleted_child_events AS (
 DELETE FROM issue_child_event WHERE workspace_id=$1
),
deleted_unread AS (
 DELETE FROM issue_unread WHERE workspace_id=$1
),
deleted_notify_cursors AS (
 DELETE FROM issue_notify_cursor WHERE workspace_id=$1
),
deleted_pending_reports AS (
 DELETE FROM issue_pending_report WHERE workspace_id=$1
),
deleted_description_collab_state AS (
 DELETE FROM issue_description_collab_state WHERE workspace_id=$1
),
deleted_description_revisions AS (
 DELETE FROM issue_description_revision WHERE workspace_id=$1
),
deleted_issues AS (
    DELETE FROM issue WHERE issue.workspace_id = $1
),
deleted_labels AS (
    DELETE FROM issue_label WHERE issue_label.workspace_id = $1
),
deleted_properties AS (
    DELETE FROM issue_property WHERE issue_property.workspace_id = $1
),
deleted_issue_views AS (
    DELETE FROM issue_view WHERE issue_view.workspace_id = $1
),
deleted_issue_view_preferences AS (
    DELETE FROM issue_view_preference
    WHERE issue_view_preference.workspace_id = $1
)
DELETE FROM quick_action WHERE quick_action.workspace_id = $1;

-- name: DeleteWorkspaceAutopilotRuns :exec
DELETE FROM autopilot_run
WHERE autopilot_id IN (
    SELECT id FROM autopilot WHERE autopilot.workspace_id = $1
);

-- name: DeleteWorkspaceAutopilotQuotaReservations :exec
DELETE FROM autopilot_quota_reservation
WHERE autopilot_quota_reservation.workspace_id = $1;

-- name: DeleteWorkspaceAutopilotQuotaPeriods :exec
DELETE FROM autopilot_quota_period
WHERE autopilot_quota_period.workspace_id = $1;

-- name: DeleteWorkspaceAppToolCallQuotaPeriods :exec
DELETE FROM app_tool_call_quota_period
WHERE app_tool_call_quota_period.workspace_id = $1;

-- name: DeleteWorkspaceEntitlementLimitOverages :exec
DELETE FROM entitlement_limit_overage
WHERE entitlement_limit_overage.workspace_id = $1;

-- name: DeleteWorkspaceEntitlementFeatureAttempts :exec
DELETE FROM entitlement_feature_attempt
WHERE entitlement_feature_attempt.workspace_id = $1;

-- name: DeleteWorkspaceDashboardRangeViews :exec
DELETE FROM dashboard_range_view
WHERE dashboard_range_view.workspace_id = $1;

-- name: DeleteWorkspaceStorageCleanupPreviews :exec
DELETE FROM storage_cleanup_preview
WHERE storage_cleanup_preview.workspace_id = $1;

-- name: DeleteWorkspaceStorageCleanupPreviewAttachments :exec
DELETE FROM storage_cleanup_preview_attachment
WHERE storage_cleanup_preview_attachment.workspace_id = $1;

-- name: DeleteWorkspaceAutopilotChildren :exec
WITH
deleted_triggers AS (
    DELETE FROM autopilot_trigger
    WHERE autopilot_id IN (
        SELECT id FROM autopilot WHERE autopilot.workspace_id = $1
    )
)
DELETE FROM autopilot_rule_version
WHERE autopilot_rule_version.workspace_id = $1;

-- name: LockWorkspaceAutopilotsForDelete :exec
-- Run right before DeleteWorkspaceAutopilots, which would take the same row
-- locks at the same point, so teardown's lock order is unchanged.
--
-- The write fence for the autopilots' runs and triggers. CreateAutopilotRun and
-- CreateAutopilotTrigger take FOR KEY SHARE on the autopilot, so a run or
-- trigger written after DeleteWorkspaceAutopilotRuns or
-- DeleteWorkspaceAutopilotChildren swept the table has either committed before
-- this lock, and DeleteWorkspaceAutopilots, a later statement, deletes it; or it
-- waits, finds the autopilot gone, and writes no row. That is what the
-- autopilot_id foreign keys' cascade did (MUL-11571).
SELECT 1 FROM autopilot WHERE autopilot.workspace_id = $1 FOR UPDATE;

-- name: DeleteWorkspaceAutopilots :exec
-- After LockWorkspaceAutopilotsForDelete: deletes the runs and triggers written
-- since the earlier steps, then the autopilots.
WITH ws_autopilots AS MATERIALIZED (
    SELECT id FROM autopilot WHERE autopilot.workspace_id = $1
),
deleted_late_runs AS (
    DELETE FROM autopilot_run WHERE autopilot_id IN (SELECT id FROM ws_autopilots)
),
deleted_late_triggers AS (
    DELETE FROM autopilot_trigger WHERE autopilot_id IN (SELECT id FROM ws_autopilots)
)
DELETE FROM autopilot WHERE autopilot.workspace_id = $1;

-- name: DeleteWorkspacePullRequests :exec
WITH deleted_github_prs AS (
    DELETE FROM github_pull_request
    WHERE github_pull_request.workspace_id = $1
)
DELETE FROM vcs_pull_request WHERE vcs_pull_request.workspace_id = $1;

-- name: DeleteWorkspaceConnections :exec
WITH deleted_github_installations AS (
    DELETE FROM github_installation
    WHERE github_installation.workspace_id = $1
)
DELETE FROM vcs_connection WHERE vcs_connection.workspace_id = $1;

-- name: LockWorkspaceSquadsForDelete :exec
-- Run right before DeleteWorkspaceSquadsAndSkills, which would take the same
-- row locks at the same point, so teardown's lock order is unchanged.
--
-- The write fence for squad members. AddSquadMember takes FOR KEY SHARE on the
-- squad, so a member added after DeleteWorkspaceLeafData swept the table has
-- either committed before this lock, and DeleteWorkspaceSquadsAndSkills, a later
-- statement, deletes it; or it waits, finds the squad gone, and writes no row.
-- That is what the squad_id foreign key's cascade did (MUL-11571).
SELECT 1 FROM squad WHERE squad.workspace_id = $1 FOR UPDATE;

-- name: DeleteWorkspaceSquadsAndSkills :exec
-- After LockWorkspaceSquadsForDelete: deletes the squad members added since
-- DeleteWorkspaceLeafData, then the squads.
WITH deleted_late_squad_members AS (
    DELETE FROM squad_member
    WHERE squad_id IN (SELECT squad.id FROM squad WHERE squad.workspace_id = $1)
),
deleted_squads AS (
    DELETE FROM squad WHERE squad.workspace_id = $1
),
deleted_skill_versions AS (
    -- Keyed by skill_id so the delete uses idx_skill_version_skill_version.
    DELETE FROM skill_version
    WHERE skill_version.skill_id IN (SELECT skill.id FROM skill WHERE skill.workspace_id = $1)
)
DELETE FROM skill WHERE skill.workspace_id = $1;

-- name: DeleteWorkspacePluginData :exec
-- Plugin relationships have no foreign keys or cascades. Storage and secrets
-- hang off the installation, so both leaf tables are cleared through the
-- workspace's installation ids before the installations themselves.
WITH installations AS MATERIALIZED (
    SELECT plugin_installation.id
    FROM plugin_installation
    WHERE plugin_installation.workspace_id = $1
),
deleted_storage AS (
    DELETE FROM plugin_storage
    WHERE installation_id IN (SELECT id FROM installations)
),
deleted_secrets AS (
    DELETE FROM plugin_secret
    WHERE installation_id IN (SELECT id FROM installations)
),
deleted_hook_schedules AS (
    DELETE FROM plugin_hook_schedule
    WHERE installation_id IN (SELECT id FROM installations)
),
-- Hook call records are workspace-scoped in their own right, so this deletes by
-- workspace rather than through the installation ids: a row whose installation
-- was already uninstalled would otherwise survive the workspace it described.
deleted_invocations AS (
    DELETE FROM plugin_invocation
    WHERE workspace_id = $1
),
-- Published artifacts are workspace-scoped too, and independent of whether
-- anything installed them. Deleting the workspace without these would leave the
-- stored bundles as the largest orphan the plugin surface can produce.
versions AS MATERIALIZED (
    SELECT plugin_package_version.id
    FROM plugin_package_version
    WHERE plugin_package_version.workspace_id = $1
),
deleted_package_files AS (
    DELETE FROM plugin_package_file
    WHERE version_id IN (SELECT id FROM versions)
),
deleted_package_versions AS (
    DELETE FROM plugin_package_version
    WHERE workspace_id = $1
),
deleted_packages AS (
    DELETE FROM plugin_package
    WHERE workspace_id = $1
)
DELETE FROM plugin_installation WHERE id IN (SELECT id FROM installations);

-- name: DeleteWorkspaceAgents :exec
DELETE FROM agent WHERE agent.workspace_id = $1;

-- name: DeleteWorkspaceRuntimesAndProjects :exec
WITH
deleted_runtimes AS (
    DELETE FROM agent_runtime WHERE agent_runtime.workspace_id = $1
),
deleted_runtime_rate_limits AS (
    DELETE FROM runtime_rate_limit WHERE runtime_rate_limit.workspace_id = $1
),
deleted_profiles AS (
    DELETE FROM runtime_profile WHERE runtime_profile.workspace_id = $1
),
deleted_channel_posts AS (
    DELETE FROM project_channel_post WHERE project_channel_post.workspace_id = $1
),
deleted_channel_readers AS (
    DELETE FROM project_channel_reader WHERE project_channel_reader.workspace_id = $1
),
deleted_project_member_chats AS (
    DELETE FROM project_member_chat WHERE project_member_chat.workspace_id = $1
),
deleted_project_members AS (
    DELETE FROM project_member WHERE project_member.workspace_id = $1
),
deleted_project_subscribers AS (
    DELETE FROM project_subscriber WHERE project_subscriber.workspace_id = $1
),
deleted_project_folders AS (
    DELETE FROM project_folder WHERE project_folder.workspace_id = $1
),
deleted_secret_findings AS (
    DELETE FROM secret_finding WHERE secret_finding.workspace_id = $1
),
deleted_secret_scan_settings AS (
    DELETE FROM secret_scan_setting WHERE secret_scan_setting.workspace_id = $1
)
DELETE FROM project WHERE project.workspace_id = $1;

-- name: DeleteWorkspaceAdministration :exec
WITH
deleted_members AS (
    DELETE FROM member WHERE member.workspace_id = $1
),
deleted_notification_preferences AS (
    DELETE FROM notification_preference
    WHERE notification_preference.workspace_id = $1
),
deleted_pins AS (
    DELETE FROM pinned_item WHERE pinned_item.workspace_id = $1
),
deleted_daemon_tokens AS (
    DELETE FROM daemon_token WHERE daemon_token.workspace_id = $1
),
-- Feedback and invitations belong to nothing else in the workspace;
-- idx_feedback_workspace and idx_workspace_invitation_workspace serve these.
detached_feedback AS (
    UPDATE feedback
    SET workspace_id = NULL
    WHERE feedback.workspace_id = $1
),
detached_client_usage AS (
    UPDATE client_usage_daily
    SET workspace_id = NULL
    WHERE client_usage_daily.workspace_id = $1
),
deleted_share_links AS (
    DELETE FROM workspace_share_link
    WHERE workspace_share_link.workspace_id = $1
)
DELETE FROM workspace_invitation
WHERE workspace_invitation.workspace_id = $1;

-- name: DeleteWorkspacePersonalAccessTokens :many
-- Delete PATs pinned to the deleted workspace (leaving global PATs with
-- workspace_id IS NULL untouched) and return their hashes for cache eviction.
DELETE FROM personal_access_token
WHERE workspace_id = $1
RETURNING token_hash;

-- name: DeleteWorkspaceMCPOAuthData :exec
-- Delete workspace-bound MCP OAuth auth codes, tokens, and grants.
WITH
    deleted_codes AS (
        DELETE FROM mcp_oauth_auth_code
        WHERE mcp_oauth_auth_code.workspace_id = $1
    ),
    deleted_tokens AS (
        DELETE FROM mcp_oauth_token
        WHERE mcp_oauth_token.workspace_id = $1
    )
DELETE FROM mcp_oauth_grant
WHERE mcp_oauth_grant.workspace_id = $1;

-- name: DeleteWorkspaceMCPCallLogs :exec
DELETE FROM mcp_call_log
WHERE workspace_id = $1;
