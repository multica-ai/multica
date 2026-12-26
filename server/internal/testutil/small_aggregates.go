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
// where together with what named them: their chat sessions and what pointed at
// those sessions (chatSessionRows), their tasks and what DeleteTasksWhere
// clears for them, their skill assignments, daemon connections and task
// tokens, and their Lark installations with the rows under those. An agent
// that still leads a squad is left in place, as squad.leader_id's ON DELETE
// RESTRICT left it: delete the squad first.
//
// The keys that did this went in migrations 966-971 (MUL-11576) and 993-1024
// (MUL-11577), and chat_message, task_message, agent_skill and the Lark tables
// below an installation have no workspace_id, so a row whose agent is gone
// would be out of reach of every later cleanup.
//
// where is appended to `SELECT id FROM agent WHERE `, with its parameters
// numbered from $1.
func DeleteAgentsWhere(where string) string {
	return strings.Replace(deleteAgentsSQL, "<where>", where, 1)
}

// DeleteAgentByID is DeleteAgentsWhere for the agent whose id is $1.
var DeleteAgentByID = DeleteAgentsWhere("id = $1")

const deleteAgentsSQL = `
WITH doomed_agents AS MATERIALIZED (
    SELECT id FROM agent
    WHERE (<where>)
      AND NOT EXISTS (SELECT 1 FROM squad WHERE squad.leader_id = agent.id)
),
doomed_chat_sessions AS MATERIALIZED (
    SELECT id FROM chat_session WHERE agent_id IN (SELECT id FROM doomed_agents)
),
doomed_tasks AS MATERIALIZED (
    SELECT id FROM agent_task_queue WHERE agent_id IN (SELECT id FROM doomed_agents)
),
doomed_lark_installations AS MATERIALIZED (
    SELECT id FROM lark_installation WHERE agent_id IN (SELECT id FROM doomed_agents)
),` + chatSessionRows + `,` + taskDependents + `,
detached_tasks AS (
    UPDATE agent_task_queue SET
        chat_session_id = CASE WHEN chat_session_id IN (SELECT id FROM doomed_chat_sessions) THEN NULL ELSE chat_session_id END,
        parent_task_id = CASE WHEN parent_task_id IN (SELECT id FROM doomed_tasks) THEN NULL ELSE parent_task_id END
    WHERE (chat_session_id IN (SELECT id FROM doomed_chat_sessions) OR parent_task_id IN (SELECT id FROM doomed_tasks))
      AND id NOT IN (SELECT id FROM doomed_tasks)
),
detached_autopilot_runs AS (
    UPDATE autopilot_run SET task_id = NULL WHERE task_id IN (SELECT id FROM doomed_tasks)
),
detached_lark_outbound_card_messages AS (
    UPDATE lark_outbound_card_message SET task_id = NULL
    WHERE task_id IN (SELECT id FROM doomed_tasks)
      AND chat_session_id NOT IN (SELECT id FROM doomed_chat_sessions)
),
deleted_tasks AS (
    DELETE FROM agent_task_queue WHERE id IN (SELECT id FROM doomed_tasks)
),
deleted_chat_sessions AS (
    DELETE FROM chat_session WHERE id IN (SELECT id FROM doomed_chat_sessions)
),
deleted_project_limits AS (
    DELETE FROM agent_project_admission WHERE agent_id IN (SELECT id FROM doomed_agents)
),
deleted_agent_skills AS (
    DELETE FROM agent_skill WHERE agent_id IN (SELECT id FROM doomed_agents)
),
deleted_daemon_connections AS (
    DELETE FROM daemon_connection WHERE agent_id IN (SELECT id FROM doomed_agents)
),
deleted_agent_task_tokens AS (
    DELETE FROM task_token WHERE agent_id IN (SELECT id FROM doomed_agents)
),` + larkInstallationDependents + `,
deleted_lark_installations AS (
    DELETE FROM lark_installation WHERE id IN (SELECT id FROM doomed_lark_installations)
)
DELETE FROM agent WHERE id IN (SELECT id FROM doomed_agents)
`

// larkInstallationDependents are the CTE arms that clear what pointed at the
// installations in doomed_lark_installations, the work of the keys migration
// 993 dropped. The last arm has no trailing comma.
const larkInstallationDependents = `
deleted_lark_binding_tokens AS (
    DELETE FROM lark_binding_token WHERE installation_id IN (SELECT id FROM doomed_lark_installations)
),
deleted_lark_installation_chat_bindings AS (
    DELETE FROM lark_chat_session_binding WHERE installation_id IN (SELECT id FROM doomed_lark_installations)
),
deleted_lark_inbound_message_dedup AS (
    DELETE FROM lark_inbound_message_dedup WHERE installation_id IN (SELECT id FROM doomed_lark_installations)
),
deleted_lark_user_bindings AS (
    DELETE FROM lark_user_binding WHERE installation_id IN (SELECT id FROM doomed_lark_installations)
),
detached_lark_inbound_audit AS (
    UPDATE lark_inbound_audit SET installation_id = NULL
    WHERE installation_id IN (SELECT id FROM doomed_lark_installations)
)`

// DeleteLarkInstallationByID deletes the Lark installation whose id is $1
// together with what pointed at it, the work of the keys migration 993 dropped
// (MUL-11577).
const DeleteLarkInstallationByID = `
WITH doomed_lark_installations AS MATERIALIZED (
    SELECT id FROM lark_installation WHERE id = $1
),` + larkInstallationDependents + `
DELETE FROM lark_installation WHERE id IN (SELECT id FROM doomed_lark_installations)
`

// chatSessionDependents are the CTE arms that clear what pointed at the
// sessions in doomed_chat_sessions, the work of the keys migrations 966-971
// dropped: chatSessionRows, and agent_task_queue.chat_session_id set to NULL.
// The last arm has no trailing comma.
const chatSessionDependents = chatSessionRows + `,
detached_chat_tasks AS (
    UPDATE agent_task_queue SET chat_session_id = NULL
    WHERE chat_session_id IN (SELECT id FROM doomed_chat_sessions)
)`

// chatSessionRows are the arms of chatSessionDependents that delete rows. A
// statement that also deletes tasks nulls chat_session_id itself, in the same
// UPDATE as any other column it nulls. The last arm has no trailing comma.
const chatSessionRows = `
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

// DeleteAutopilotsWhere returns one statement that deletes the autopilots
// matching where together with their runs, triggers and webhook deliveries,
// which their foreign keys used to cascade to until migrations 994-996
// (MUL-11577). autopilot_run and autopilot_trigger have no workspace_id.
//
// where is appended to `SELECT id FROM autopilot WHERE `, with its parameters
// numbered from $1.
func DeleteAutopilotsWhere(where string) string {
	return strings.Replace(deleteAutopilotsSQL, "<where>", where, 1)
}

// DeleteAutopilotByID is DeleteAutopilotsWhere for the autopilot whose id is
// $1.
var DeleteAutopilotByID = DeleteAutopilotsWhere("id = $1")

const deleteAutopilotsSQL = `
WITH doomed_autopilots AS MATERIALIZED (
    SELECT id FROM autopilot WHERE <where>
),
deleted_autopilot_runs AS (
    DELETE FROM autopilot_run WHERE autopilot_id IN (SELECT id FROM doomed_autopilots)
),
deleted_autopilot_triggers AS (
    DELETE FROM autopilot_trigger WHERE autopilot_id IN (SELECT id FROM doomed_autopilots)
),
deleted_webhook_deliveries AS (
    DELETE FROM webhook_delivery WHERE autopilot_id IN (SELECT id FROM doomed_autopilots)
)
DELETE FROM autopilot WHERE id IN (SELECT id FROM doomed_autopilots)
`

// DeleteSquadsWhere returns one statement that deletes the squads matching
// where together with their members, which squad_member's foreign key used to
// cascade to until migration 997 (MUL-11577). squad_member has no
// workspace_id.
//
// where is appended to `SELECT id FROM squad WHERE `, with its parameters
// numbered from $1.
func DeleteSquadsWhere(where string) string {
	return strings.Replace(deleteSquadsSQL, "<where>", where, 1)
}

// DeleteSquadByID is DeleteSquadsWhere for the squad whose id is $1.
var DeleteSquadByID = DeleteSquadsWhere("id = $1")

const deleteSquadsSQL = `
WITH doomed_squads AS MATERIALIZED (
    SELECT id FROM squad WHERE <where>
),
deleted_squad_members AS (
    DELETE FROM squad_member WHERE squad_id IN (SELECT id FROM doomed_squads)
)
DELETE FROM squad WHERE id IN (SELECT id FROM doomed_squads)
`

// DeleteLabelsWhere returns one statement that deletes the issue labels
// matching where together with their issue assignments, which issue_to_label's
// foreign key used to cascade to until migration 998 (MUL-11577).
// issue_to_label has no workspace_id.
//
// where is appended to `SELECT id FROM issue_label WHERE `, with its
// parameters numbered from $1.
func DeleteLabelsWhere(where string) string {
	return strings.Replace(deleteLabelsSQL, "<where>", where, 1)
}

// DeleteLabelByID is DeleteLabelsWhere for the label whose id is $1.
var DeleteLabelByID = DeleteLabelsWhere("id = $1")

const deleteLabelsSQL = `
WITH doomed_labels AS MATERIALIZED (
    SELECT id FROM issue_label WHERE <where>
),
deleted_issue_labels AS (
    DELETE FROM issue_to_label WHERE label_id IN (SELECT id FROM doomed_labels)
)
DELETE FROM issue_label WHERE id IN (SELECT id FROM doomed_labels)
`
