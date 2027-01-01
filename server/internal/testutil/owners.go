package testutil

import "strings"

// The statements in this file and in DeleteAgentsWhere stand in for the
// foreign keys migrations 993-1026 dropped (MUL-11577): from a task, an issue,
// an agent or a runtime to the rows that named it. Production deletes those
// through DeleteTaskBatch, DeleteIssue, DeleteSystemAgents, DeleteAgentRuntime
// and workspace teardown, which clear these rows themselves, but tests delete
// the parent directly, and every DB-backed package shares one database. Several
// of the children (task_message, task_usage, issue_dependency, issue_subscriber,
// issue_to_label, ...) have no workspace_id, so a row left behind is out of
// reach of every later cleanup, including the workspace's.
//
// Each statement does in one round trip what the keys did: delete the rows
// that cascaded, set to NULL the columns that were ON DELETE SET NULL, and
// leave the parent in place where a key was ON DELETE RESTRICT. Postgres
// applies only one change to a row that two arms of one statement touch, so
// an arm that nulls a column skips the rows another arm deletes, and a row
// that needs two columns nulled gets them from a single UPDATE.

// DeleteTasksWhere returns one statement that deletes the agent tasks matching
// where together with their messages, usage rows and tokens, and clears
// agent_task_queue.parent_task_id, autopilot_run.task_id and
// lark_outbound_card_message.task_id where those named a deleted task.
//
// where is appended to `SELECT id FROM agent_task_queue WHERE `, with its
// parameters numbered from $1.
func DeleteTasksWhere(where string) string {
	return "WITH doomed_tasks AS MATERIALIZED (\n    SELECT id FROM agent_task_queue WHERE " + where + "\n)," +
		taskDependents + `,
detached_tasks AS (
    UPDATE agent_task_queue SET parent_task_id = NULL
    WHERE parent_task_id IN (SELECT id FROM doomed_tasks)
      AND id NOT IN (SELECT id FROM doomed_tasks)
),
detached_autopilot_runs AS (
    UPDATE autopilot_run SET task_id = NULL WHERE task_id IN (SELECT id FROM doomed_tasks)
),
detached_lark_outbound_card_messages AS (
    UPDATE lark_outbound_card_message SET task_id = NULL WHERE task_id IN (SELECT id FROM doomed_tasks)
)
DELETE FROM agent_task_queue WHERE id IN (SELECT id FROM doomed_tasks)
`
}

// DeleteTaskByID is DeleteTasksWhere for the task whose id is $1.
var DeleteTaskByID = DeleteTasksWhere("id = $1")

// taskDependents are the CTE arms that delete the rows that cascaded from the
// tasks in doomed_tasks (migrations 1005-1007). The arms that null a column are
// left to each statement, since what else it deletes decides which rows they
// must skip. The last arm has no trailing comma.
const taskDependents = `
deleted_task_messages AS (
    DELETE FROM task_message WHERE task_id IN (SELECT id FROM doomed_tasks)
),
deleted_task_usage AS (
    DELETE FROM task_usage WHERE task_id IN (SELECT id FROM doomed_tasks)
),
deleted_task_tokens AS (
    DELETE FROM task_token WHERE task_id IN (SELECT id FROM doomed_tasks)
)`

// DeleteIssuesWhere returns one statement that deletes the issues matching
// where together with their tasks (and what DeleteTasksWhere clears for them),
// activity, attachments, comments, inbox items, dependencies, pull request
// links, reactions, subscribers and labels, and clears issue.parent_issue_id
// and autopilot_run.issue_id where those named a deleted issue. As with the
// keys it replaces, a comment's own children are left to the workspace.
//
// where is appended to `SELECT id FROM issue WHERE `, with its parameters
// numbered from $1.
func DeleteIssuesWhere(where string) string {
	return strings.Replace(deleteIssuesSQL, "<where>", where, 1)
}

// DeleteIssueByID is DeleteIssuesWhere for the issue whose id is $1.
var DeleteIssueByID = DeleteIssuesWhere("id = $1")

const deleteIssuesSQL = `
WITH doomed_issues AS MATERIALIZED (
    SELECT id FROM issue WHERE <where>
),
doomed_tasks AS MATERIALIZED (
    SELECT id FROM agent_task_queue WHERE issue_id IN (SELECT id FROM doomed_issues)
),` + taskDependents + `,
detached_tasks AS (
    UPDATE agent_task_queue SET parent_task_id = NULL
    WHERE parent_task_id IN (SELECT id FROM doomed_tasks)
      AND id NOT IN (SELECT id FROM doomed_tasks)
),
detached_autopilot_runs AS (
    UPDATE autopilot_run SET
        issue_id = CASE WHEN issue_id IN (SELECT id FROM doomed_issues) THEN NULL ELSE issue_id END,
        task_id = CASE WHEN task_id IN (SELECT id FROM doomed_tasks) THEN NULL ELSE task_id END
    WHERE issue_id IN (SELECT id FROM doomed_issues) OR task_id IN (SELECT id FROM doomed_tasks)
),
detached_lark_outbound_card_messages AS (
    UPDATE lark_outbound_card_message SET task_id = NULL WHERE task_id IN (SELECT id FROM doomed_tasks)
),
deleted_tasks AS (
    DELETE FROM agent_task_queue WHERE id IN (SELECT id FROM doomed_tasks)
),
deleted_activity_log AS (
    DELETE FROM activity_log WHERE issue_id IN (SELECT id FROM doomed_issues)
),
deleted_attachments AS (
    DELETE FROM attachment WHERE issue_id IN (SELECT id FROM doomed_issues)
),
deleted_comments AS (
    DELETE FROM comment WHERE issue_id IN (SELECT id FROM doomed_issues)
),
deleted_inbox_items AS (
    DELETE FROM inbox_item WHERE issue_id IN (SELECT id FROM doomed_issues)
),
deleted_issue_dependencies AS (
    DELETE FROM issue_dependency
    WHERE issue_id IN (SELECT id FROM doomed_issues)
       OR depends_on_issue_id IN (SELECT id FROM doomed_issues)
),
deleted_issue_pull_requests AS (
    DELETE FROM issue_pull_request WHERE issue_id IN (SELECT id FROM doomed_issues)
),
deleted_issue_reactions AS (
    DELETE FROM issue_reaction WHERE issue_id IN (SELECT id FROM doomed_issues)
),
deleted_issue_notification_levels AS (
    DELETE FROM issue_notification_level WHERE issue_id IN (SELECT id FROM doomed_issues)
),
deleted_issue_subscribers AS (
    DELETE FROM issue_subscriber WHERE issue_id IN (SELECT id FROM doomed_issues)
),
deleted_issue_labels AS (
    DELETE FROM issue_to_label WHERE issue_id IN (SELECT id FROM doomed_issues)
),
detached_child_issues AS (
    UPDATE issue SET parent_issue_id = NULL
    WHERE parent_issue_id IN (SELECT id FROM doomed_issues)
      AND id NOT IN (SELECT id FROM doomed_issues)
)
DELETE FROM issue WHERE id IN (SELECT id FROM doomed_issues)
`

// DeleteRuntimesWhere returns one statement that deletes the runtimes matching
// where together with their tasks (and what DeleteTasksWhere clears for them),
// and clears chat_session.runtime_id where it named a deleted runtime. A
// runtime an agent is still bound to is left in place, as agent.runtime_id's
// ON DELETE RESTRICT left it: delete the agent first.
//
// where is appended to `SELECT id FROM agent_runtime WHERE `, with its
// parameters numbered from $1.
func DeleteRuntimesWhere(where string) string {
	return strings.Replace(deleteRuntimesSQL, "<where>", where, 1)
}

// DeleteRuntimeByID is DeleteRuntimesWhere for the runtime whose id is $1.
var DeleteRuntimeByID = DeleteRuntimesWhere("id = $1")

const deleteRuntimesSQL = `
WITH doomed_runtimes AS MATERIALIZED (
    SELECT id FROM agent_runtime
    WHERE (<where>)
      AND NOT EXISTS (SELECT 1 FROM agent WHERE agent.runtime_id = agent_runtime.id)
),
doomed_tasks AS MATERIALIZED (
    SELECT id FROM agent_task_queue WHERE runtime_id IN (SELECT id FROM doomed_runtimes)
),` + taskDependents + `,
detached_tasks AS (
    UPDATE agent_task_queue SET parent_task_id = NULL
    WHERE parent_task_id IN (SELECT id FROM doomed_tasks)
      AND id NOT IN (SELECT id FROM doomed_tasks)
),
detached_autopilot_runs AS (
    UPDATE autopilot_run SET task_id = NULL WHERE task_id IN (SELECT id FROM doomed_tasks)
),
detached_lark_outbound_card_messages AS (
    UPDATE lark_outbound_card_message SET task_id = NULL WHERE task_id IN (SELECT id FROM doomed_tasks)
),
deleted_tasks AS (
    DELETE FROM agent_task_queue WHERE id IN (SELECT id FROM doomed_tasks)
),
detached_chat_sessions AS (
    UPDATE chat_session SET runtime_id = NULL WHERE runtime_id IN (SELECT id FROM doomed_runtimes)
)
DELETE FROM agent_runtime WHERE id IN (SELECT id FROM doomed_runtimes)
`
