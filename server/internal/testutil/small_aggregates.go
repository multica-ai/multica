package testutil

import "strings"

// DeleteChatSessionsWhere returns one statement that deletes the chat sessions
// matching where together with the rows that pointed at them, or at their
// messages, through a cascading foreign key, and clears
// agent_task_queue.chat_session_id where that key used to set it to NULL.
//
// Migrations 966-971 dropped those keys (MUL-11576). Production deletes a chat
// session through service.DeleteChatSessionRows, which clears these rows
// itself, but tests delete the row directly, and chat_message has no
// workspace_id: a message whose session is gone is out of reach of every later
// cleanup, including the workspace's.
//
// where is appended to `SELECT id FROM chat_session WHERE `, with its
// parameters numbered from $1.
func DeleteChatSessionsWhere(where string) string {
	return "WITH doomed_chat_sessions AS MATERIALIZED (\n    SELECT id FROM chat_session WHERE " + where + "\n)," +
		chatSessionDependents +
		"\nDELETE FROM chat_session WHERE id IN (SELECT id FROM doomed_chat_sessions)\n"
}

// DeleteChatSessionByID is DeleteChatSessionsWhere for the session whose id is
// $1.
var DeleteChatSessionByID = DeleteChatSessionsWhere("id = $1")

// DeleteAgentsWhere returns one statement that deletes the agents matching
// where together with their chat sessions and what pointed at those sessions
// (chatSessionDependents). The agent's own legacy keys still cascade to the
// sessions, but no longer on to their messages (migrations 966-971), and
// chat_message has no workspace_id, so a message whose session went with its
// agent is out of reach of every later cleanup. Rows the agent's remaining
// keys cover (tasks, skills, tokens) still go with it, as before.
//
// where is appended to `SELECT id FROM agent WHERE `, with its parameters
// numbered from $1.
func DeleteAgentsWhere(where string) string {
	return "WITH doomed_agents AS MATERIALIZED (\n    SELECT id FROM agent WHERE " + where + "\n),\n" +
		"doomed_chat_sessions AS MATERIALIZED (\n    SELECT id FROM chat_session WHERE agent_id IN (SELECT id FROM doomed_agents)\n)," +
		chatSessionDependents + ",\n" +
		"deleted_chat_sessions AS (\n    DELETE FROM chat_session WHERE id IN (SELECT id FROM doomed_chat_sessions)\n)\n" +
		"DELETE FROM agent WHERE id IN (SELECT id FROM doomed_agents)\n"
}

// DeleteAgentByID is DeleteAgentsWhere for the agent whose id is $1.
var DeleteAgentByID = DeleteAgentsWhere("id = $1")

// chatSessionDependents are the CTE arms that clear what pointed at the
// sessions in doomed_chat_sessions, the work of the keys migrations 966-971
// dropped. The last arm has no trailing comma.
const chatSessionDependents = `
doomed_chat_messages AS MATERIALIZED (
    SELECT id FROM chat_message WHERE chat_session_id IN (SELECT id FROM doomed_chat_sessions)
),
deleted_chat_attachments AS (
    DELETE FROM attachment
    WHERE chat_session_id IN (SELECT id FROM doomed_chat_sessions)
       OR chat_message_id IN (SELECT id FROM doomed_chat_messages)
),
deleted_chat_messages AS (
    DELETE FROM chat_message WHERE id IN (SELECT id FROM doomed_chat_messages)
),
deleted_lark_chat_session_bindings AS (
    DELETE FROM lark_chat_session_binding WHERE chat_session_id IN (SELECT id FROM doomed_chat_sessions)
),
deleted_lark_outbound_card_messages AS (
    DELETE FROM lark_outbound_card_message WHERE chat_session_id IN (SELECT id FROM doomed_chat_sessions)
),
detached_chat_tasks AS (
    UPDATE agent_task_queue SET chat_session_id = NULL
    WHERE chat_session_id IN (SELECT id FROM doomed_chat_sessions)
)`

// DeleteSkillsWhere returns one statement that deletes the skills matching
// where together with their files and agent assignments, which their foreign
// keys used to cascade to until migrations 979-980 (MUL-11576). skill_file has
// no workspace_id, so a file whose skill is gone is out of reach of every later
// cleanup.
//
// where is appended to `SELECT id FROM skill WHERE `, with its parameters
// numbered from $1.
func DeleteSkillsWhere(where string) string {
	return strings.Replace(deleteSkillsSQL, "<where>", where, 1)
}

// DeleteSkillByID is DeleteSkillsWhere for the skill whose id is $1.
var DeleteSkillByID = DeleteSkillsWhere("id = $1")

const deleteSkillsSQL = `
WITH doomed_skills AS MATERIALIZED (
    SELECT id FROM skill WHERE <where>
),
deleted_skill_files AS (
    DELETE FROM skill_file WHERE skill_id IN (SELECT id FROM doomed_skills)
),
deleted_agent_skills AS (
    DELETE FROM agent_skill WHERE skill_id IN (SELECT id FROM doomed_skills)
)
DELETE FROM skill WHERE id IN (SELECT id FROM doomed_skills)
`
