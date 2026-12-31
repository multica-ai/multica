package testutil

import "strings"

// DeleteUsersWhere returns one statement that deletes the users matching where
// together with the rows that pointed at them through a cascading foreign key,
// and clears connected_by_id where that key used to set it to NULL.
//
// Migrations 936-946 dropped those keys (MUL-11571). Production never deletes a
// user, so nothing replaced them there, but tests do, and every DB-backed
// package shares one database: a test that deleted only the "user" row would
// now leave the user's memberships, pins, tokens and chat sessions behind for
// the next test to trip over. The chat sessions go with what pointed at them
// (chatSessionDependents), and the memberships with their Lark bindings, whose
// keys migrations 966-981 dropped (MUL-11576). Rows the old keys refused to
// orphan (agents, runtimes, skills, invitations, Lark installations) are left
// alone, as before; delete them, or their workspace, as the test always had
// to.
//
// where is appended to `SELECT id FROM "user" WHERE `, with its parameters
// numbered from $1.
func DeleteUsersWhere(where string) string {
	return strings.Replace(deleteUsersSQL, "<where>", where, 1)
}

// DeleteUserByID and DeleteUserByEmail are DeleteUsersWhere for the two ways
// tests name the user they clean up: pass the id or the email as $1.
var (
	DeleteUserByID    = DeleteUsersWhere("id = $1")
	DeleteUserByEmail = DeleteUsersWhere("email = $1")
)

const deleteUsersSQL = `
WITH doomed AS MATERIALIZED (
    SELECT id FROM "user" WHERE <where>
),
doomed_chat_sessions AS MATERIALIZED (
    SELECT id FROM chat_session WHERE creator_id IN (SELECT id FROM doomed)
),` + chatSessionDependents + `,
deleted_chat_sessions AS (
    DELETE FROM chat_session WHERE id IN (SELECT id FROM doomed_chat_sessions)
),
deleted_feedback AS (
    DELETE FROM feedback WHERE user_id IN (SELECT id FROM doomed)
),
deleted_members AS (
    DELETE FROM member WHERE user_id IN (SELECT id FROM doomed)
),
deleted_lark_user_bindings AS (
    DELETE FROM lark_user_binding WHERE multica_user_id IN (SELECT id FROM doomed)
),
deleted_issue_notification_levels AS (
    DELETE FROM issue_notification_level WHERE user_id IN (SELECT id FROM doomed)
),
deleted_browser_push AS (
    DELETE FROM browser_push WHERE user_id IN (SELECT id FROM doomed)
),
deleted_notification_preferences AS (
    DELETE FROM notification_preference WHERE user_id IN (SELECT id FROM doomed)
),
deleted_personal_access_tokens AS (
    DELETE FROM personal_access_token WHERE user_id IN (SELECT id FROM doomed)
),
deleted_pinned_items AS (
    DELETE FROM pinned_item WHERE user_id IN (SELECT id FROM doomed)
),
deleted_task_tokens AS (
    DELETE FROM task_token WHERE user_id IN (SELECT id FROM doomed)
),
detached_github_installations AS (
    UPDATE github_installation SET connected_by_id = NULL
    WHERE connected_by_id IN (SELECT id FROM doomed)
)
DELETE FROM "user" WHERE id IN (SELECT id FROM doomed)
`
