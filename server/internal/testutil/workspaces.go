package testutil

import "strings"

// DeleteWorkspacesWhere returns one statement that deletes the workspaces
// matching where together with every row that belongs to them, and clears
// feedback.workspace_id where its key used to set it to NULL.
//
// Migrations 908-935 dropped the keys to workspace (MUL-11574), and 966-1026
// the ones below it (MUL-11576, MUL-11577). Production deletes a workspace
// only through its teardown, which clears these tables itself, but tests delete
// the row directly, and every DB-backed package shares one database: a test
// that deleted only the workspace row would leave its members, agents, issues
// and the rest behind for the next test to trip over. The rows without a
// workspace_id are reached through the parent that has one: tasks through
// their agent, issue or runtime, chat messages through their session, and so
// on.
//
// where is appended to `SELECT id FROM workspace WHERE `, with its parameters
// numbered from $1.
func DeleteWorkspacesWhere(where string) string {
	return strings.Replace(deleteWorkspacesSQL, "<doomed>", "SELECT id FROM workspace WHERE "+where, 1)
}

var (
	// DeleteWorkspaceBySlug is DeleteWorkspacesWhere for the workspace whose
	// slug is $1.
	DeleteWorkspaceBySlug = DeleteWorkspacesWhere("slug = $1")

	// DeleteWorkspaceByID and DeleteWorkspacesByID clear the workspace whose id
	// is $1, or every workspace in the uuid array $1, and its rows even when
	// the workspace row itself is already gone, as after a test of the
	// DeleteWorkspace query, which deletes only the rows no key ever covered.
	DeleteWorkspaceByID  = strings.Replace(deleteWorkspacesSQL, "<doomed>", "SELECT $1::uuid AS id", 1)
	DeleteWorkspacesByID = strings.Replace(deleteWorkspacesSQL, "<doomed>", "SELECT unnest($1::uuid[]) AS id", 1)
)

const deleteWorkspacesSQL = `
WITH doomed AS MATERIALIZED (
    <doomed>
),
doomed_agents AS MATERIALIZED (SELECT id FROM agent WHERE workspace_id IN (SELECT id FROM doomed)),
doomed_issues AS MATERIALIZED (SELECT id FROM issue WHERE workspace_id IN (SELECT id FROM doomed)),
doomed_tasks AS MATERIALIZED (
    SELECT id FROM agent_task_queue
    WHERE agent_id IN (SELECT id FROM doomed_agents)
       OR issue_id IN (SELECT id FROM doomed_issues)
       OR runtime_id IN (SELECT id FROM agent_runtime WHERE workspace_id IN (SELECT id FROM doomed))
),
doomed_lark_installations AS MATERIALIZED (
    SELECT id FROM lark_installation WHERE workspace_id IN (SELECT id FROM doomed)
),` + taskDependents + `,` + larkInstallationDependents + `,
deleted_activity_log AS (DELETE FROM activity_log WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_agent AS (DELETE FROM agent WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_agent_runtime AS (DELETE FROM agent_runtime WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_agent_skill AS (DELETE FROM agent_skill WHERE agent_id IN (SELECT id FROM doomed_agents)),
deleted_agent_task_queue AS (DELETE FROM agent_task_queue WHERE id IN (SELECT id FROM doomed_tasks)),
deleted_attachment AS (DELETE FROM attachment WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_autopilot AS (DELETE FROM autopilot WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_autopilot_run AS (
    DELETE FROM autopilot_run
    WHERE autopilot_id IN (SELECT id FROM autopilot WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_autopilot_trigger AS (
    DELETE FROM autopilot_trigger
    WHERE autopilot_id IN (SELECT id FROM autopilot WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_chat_message AS (
    DELETE FROM chat_message
    WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_chat_session AS (DELETE FROM chat_session WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_comment AS (DELETE FROM comment WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_comment_reaction AS (DELETE FROM comment_reaction WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_daemon_connection AS (DELETE FROM daemon_connection WHERE agent_id IN (SELECT id FROM doomed_agents)),
deleted_daemon_token AS (DELETE FROM daemon_token WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_github_installation AS (DELETE FROM github_installation WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_github_pull_request AS (DELETE FROM github_pull_request WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_inbox_item AS (DELETE FROM inbox_item WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_issue AS (DELETE FROM issue WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_issue_dependency AS (
    DELETE FROM issue_dependency
    WHERE issue_id IN (SELECT id FROM doomed_issues)
       OR depends_on_issue_id IN (SELECT id FROM doomed_issues)
),
deleted_issue_label AS (DELETE FROM issue_label WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_issue_pull_request AS (DELETE FROM issue_pull_request WHERE issue_id IN (SELECT id FROM doomed_issues)),
deleted_issue_reaction AS (DELETE FROM issue_reaction WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_issue_notification_levels AS (DELETE FROM issue_notification_level WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_issue_subscriber AS (DELETE FROM issue_subscriber WHERE issue_id IN (SELECT id FROM doomed_issues)),
deleted_issue_to_label AS (
    DELETE FROM issue_to_label
    WHERE issue_id IN (SELECT id FROM doomed_issues)
       OR label_id IN (SELECT id FROM issue_label WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_lark_chat_session_binding AS (
    DELETE FROM lark_chat_session_binding
    WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_lark_installation AS (DELETE FROM lark_installation WHERE id IN (SELECT id FROM doomed_lark_installations)),
deleted_lark_outbound_card_message AS (
    DELETE FROM lark_outbound_card_message
    WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_member AS (DELETE FROM member WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_notification_preference AS (DELETE FROM notification_preference WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_pinned_item AS (DELETE FROM pinned_item WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_project AS (DELETE FROM project WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_project_resource AS (DELETE FROM project_resource WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_skill AS (DELETE FROM skill WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_skill_file AS (
    DELETE FROM skill_file
    WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_squad AS (DELETE FROM squad WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_squad_member AS (
    DELETE FROM squad_member
    WHERE squad_id IN (SELECT id FROM squad WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_task_token AS (DELETE FROM task_token WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_webhook_delivery AS (DELETE FROM webhook_delivery WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_workspace_invitation AS (DELETE FROM workspace_invitation WHERE workspace_id IN (SELECT id FROM doomed)),
detached_feedback AS (
    UPDATE feedback SET workspace_id = NULL WHERE workspace_id IN (SELECT id FROM doomed)
)
DELETE FROM workspace WHERE id IN (SELECT id FROM doomed)
`
