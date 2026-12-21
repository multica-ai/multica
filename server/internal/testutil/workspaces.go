package testutil

import "strings"

// DeleteWorkspacesWhere returns one statement that deletes the workspaces
// matching where together with the rows that pointed at them through a
// cascading foreign key, and clears feedback.workspace_id where that key used
// to set it to NULL.
//
// Migrations 908-935 dropped those keys (MUL-11574). Production deletes a
// workspace only through its teardown, which clears these tables itself, but
// tests delete the row directly, and every DB-backed package shares one
// database: a test that deleted only the workspace row would now leave its
// members, agents, issues and the rest behind for the next test to trip over.
// Rows below those (comments under an issue, tasks under an agent) still go
// with their parent's remaining keys, as before, except the ones without a
// workspace_id whose keys migrations 966-981 dropped (MUL-11576): chat
// messages and legacy Lark rows under a session, and files under a skill.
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
deleted_activity_log AS (DELETE FROM activity_log WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_agent AS (DELETE FROM agent WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_agent_runtime AS (DELETE FROM agent_runtime WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_attachment AS (DELETE FROM attachment WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_autopilot AS (DELETE FROM autopilot WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_chat_message AS (
    DELETE FROM chat_message
    WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_chat_session AS (DELETE FROM chat_session WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_comment AS (DELETE FROM comment WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_comment_reaction AS (DELETE FROM comment_reaction WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_daemon_token AS (DELETE FROM daemon_token WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_github_installation AS (DELETE FROM github_installation WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_github_pull_request AS (DELETE FROM github_pull_request WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_inbox_item AS (DELETE FROM inbox_item WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_issue AS (DELETE FROM issue WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_issue_label AS (DELETE FROM issue_label WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_issue_reaction AS (DELETE FROM issue_reaction WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_lark_binding_token AS (DELETE FROM lark_binding_token WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_lark_chat_session_binding AS (
    DELETE FROM lark_chat_session_binding
    WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id IN (SELECT id FROM doomed))
),
deleted_lark_installation AS (DELETE FROM lark_installation WHERE workspace_id IN (SELECT id FROM doomed)),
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
deleted_task_token AS (DELETE FROM task_token WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_webhook_delivery AS (DELETE FROM webhook_delivery WHERE workspace_id IN (SELECT id FROM doomed)),
deleted_workspace_invitation AS (DELETE FROM workspace_invitation WHERE workspace_id IN (SELECT id FROM doomed)),
detached_feedback AS (
    UPDATE feedback SET workspace_id = NULL WHERE workspace_id IN (SELECT id FROM doomed)
)
DELETE FROM workspace WHERE id IN (SELECT id FROM doomed)
`
