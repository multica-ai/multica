package handler

import (
	"context"
	"sort"
	"testing"
)

type workspaceDeleteAction string

const (
	workspaceDelete       workspaceDeleteAction = "delete"
	workspaceDeleteDetach workspaceDeleteAction = "detach"
	workspaceDeleteKeep   workspaceDeleteAction = "keep"
	workspaceDeleteSettle workspaceDeleteAction = "settle"
)

// workspaceDeletionManifest is the schema coverage contract for workspace
// teardown. Adding a table requires an explicit ownership decision here; the
// handler deletion graph must then implement that decision before CI passes.
var workspaceDeletionManifest = map[string]workspaceDeleteAction{
	"cloud_agent_connection":             workspaceDelete,
	"activity_log":                       workspaceDelete,
	"agent":                              workspaceDelete,
	"agent_builder_draft":                workspaceDelete,
	"agent_instruction_change":           workspaceDelete,
	"agent_invocation_target":            workspaceDelete,
	"agent_preset":                       workspaceDelete,
	"agent_preset_binding":               workspaceDelete,
	"agent_runtime":                      workspaceDelete,
	"data_encryption_key":                workspaceDeleteKeep, // Global data keys, not workspace-owned.
	"agent_skill":                        workspaceDelete,
	"agent_task_queue":                   workspaceDelete,
	"agent_to_label":                     workspaceDelete,
	"attachment":                         workspaceDelete,
	"autopilot":                          workspaceDelete,
	"autopilot_collaborator":             workspaceDelete,
	"autopilot_quota_period":             workspaceDelete,
	"autopilot_quota_reservation":        workspaceDelete,
	"autopilot_rule_version":             workspaceDelete,
	"autopilot_run":                      workspaceDelete,
	"autopilot_subscriber":               workspaceDelete,
	"autopilot_trigger":                  workspaceDelete,
	"browser_push":                       workspaceDeleteKeep, // A browser login receives alerts across workspaces. Account deletion removes it.
	"channel_binding_token":              workspaceDelete,
	"channel_chat_context_generation":    workspaceDelete,
	"channel_chat_session_binding":       workspaceDelete,
	"channel_inbound_audit":              workspaceDelete,
	"channel_inbound_message_dedup":      workspaceDelete,
	"channel_installation":               workspaceDelete,
	"channel_media_pending_object":       workspaceDeleteSettle,
	"channel_outbound_card_message":      workspaceDelete,
	"channel_outbound_message":           workspaceDelete,
	"channel_reply_delivery":             workspaceDelete,
	"channel_task_delivery":              workspaceDelete,
	"channel_typing_reaction":            workspaceDeleteSettle, // Source deletion makes retained anchors eligible for the cleanup worker.
	"channel_user_binding":               workspaceDelete,
	"chat_draft_restore":                 workspaceDelete,
	"chat_message":                       workspaceDelete,
	"chat_pinned_agent":                  workspaceDelete,
	"chat_session":                       workspaceDelete,
	"chat_session_agent_state":           workspaceDelete,
	"chat_session_run_preset":            workspaceDelete,
	"chat_submission_receipt":            workspaceDelete,
	"chat_wakeup":                        workspaceDelete,
	"cli_login_code":                     workspaceDeleteKeep, // Account-scoped one-time login codes; account deletion removes them.
	"client_usage_daily":                 workspaceDeleteDetach,
	"comment":                            workspaceDelete,
	"comment_idempotency_receipt":        workspaceDelete,
	"comment_delivery_obligation":        workspaceDelete,
	"comment_reaction":                   workspaceDelete,
	"contact_sales_inquiry":              workspaceDeleteKeep,
	"daemon_connection":                  workspaceDelete,
	"daemon_token":                       workspaceDelete,
	"dashboard_range_view":               workspaceDelete,
	"dingtalk_group_presence":            workspaceDelete,
	"dingtalk_bot_identity":              workspaceDelete,
	"dingtalk_group_route":               workspaceDelete,
	"doc":                                workspaceDelete,
	"doc_collab_state":                   workspaceDelete,
	"doc_comment":                        workspaceDelete,
	"doc_folder":                         workspaceDelete,
	"doc_revision":                       workspaceDelete,
	"doc_version":                        workspaceDelete,
	"entitlement_feature_attempt":        workspaceDelete,
	"entitlement_limit_overage":          workspaceDelete,
	"feedback":                           workspaceDeleteDetach,
	"github_installation":                workspaceDelete,
	"github_pending_check_suite":         workspaceDelete,
	"github_pending_installation":        workspaceDeleteKeep,
	"github_pull_request":                workspaceDelete,
	"github_pull_request_check_run":      workspaceDelete,
	"github_pull_request_check_suite":    workspaceDelete,
	"inbox_item":                         workspaceDelete,
	"instance_telemetry_state":           workspaceDeleteKeep,
	"issue":                              workspaceDelete,
	"issue_run_preset":                   workspaceDelete,
	"issue_wakeup":                       workspaceDelete,
	"issue_wakeup_receipt":               workspaceDelete,
	"issue_child_event":                  workspaceDelete,
	"issue_view":                         workspaceDelete,
	"issue_view_preference":              workspaceDelete,
	"issue_blocker":                      workspaceDelete,
	"issue_dependency":                   workspaceDelete,
	"issue_description_collab_state":     workspaceDelete,
	"issue_description_revision":         workspaceDelete,
	"issue_label":                        workspaceDelete,
	"issue_notify_cursor":                workspaceDelete,
	"issue_pending_report":               workspaceDelete,
	"issue_notify_sweep_state":           workspaceDeleteKeep, // Global sweeper scan cursor, not workspace-owned.
	"issue_property":                     workspaceDelete,
	"issue_pr_automation":                workspaceDelete,
	"issue_pull_request":                 workspaceDelete,
	"issue_pull_request_exclusion":       workspaceDelete,
	"issue_reaction":                     workspaceDelete,
	"issue_source_context":               workspaceDelete,
	"issue_source_context_object_intent": workspaceDeleteSettle,
	"issue_status":                       workspaceDelete,
	"issue_workflow":                     workspaceDelete,
	"issue_subscriber":                   workspaceDelete,
	"issue_to_label":                     workspaceDelete,
	"issue_unread":                       workspaceDelete,
	"issue_vcs_pull_request":             workspaceDelete,
	"lark_binding_token":                 workspaceDelete,
	"lark_chat_session_binding":          workspaceDelete,
	"lark_inbound_audit":                 workspaceDelete,
	"lark_inbound_message_dedup":         workspaceDelete,
	"lark_installation":                  workspaceDelete,
	"lark_outbound_card_message":         workspaceDelete,
	"lark_user_binding":                  workspaceDelete,
	"maintenance_job":                    workspaceDeleteKeep, // Global maintenance audit history, not workspace-owned.
	"member":                             workspaceDelete,
	"member_search_access":               workspaceDelete,
	"member_delegation_day":              workspaceDeleteKeep, // user-scoped telemetry ledger, no workspace_id
	"agent_mcp_server":                   workspaceDelete,
	"mcp_oauth_auth_code":                workspaceDelete,
	"mcp_oauth_client":                   workspaceDeleteKeep, // Global OAuth DCR client registrations, not workspace-owned.
	"mcp_oauth_grant":                    workspaceDelete,
	"mcp_oauth_token":                    workspaceDelete,
	"mcp_call_log":                       workspaceDelete,
	"storage_cleanup_preview":            workspaceDelete,
	"storage_cleanup_preview_attachment": workspaceDelete,
	"workspace_mcp_server":               workspaceDelete,
	"workspace_object_purge":             workspaceDeleteSettle, // Durable purge intent for the deleted workspace's stored objects.
	"notification_preference":            workspaceDelete,
	"personal_access_token":              workspaceDelete, // workspace-bound PATs are deleted; global PATs (workspace_id IS NULL) stay
	"pinned_item":                        workspaceDelete,
	"plugin_installation":                workspaceDelete,
	"plugin_hook_schedule":               workspaceDelete,
	"plugin_invocation":                  workspaceDelete,
	"plugin_storage":                     workspaceDelete,
	"plugin_secret":                      workspaceDelete,
	"plugin_package":                     workspaceDelete,
	"plugin_package_version":             workspaceDelete,
	"plugin_package_file":                workspaceDelete,
	"project":                            workspaceDelete,
	"project_channel_post":               workspaceDelete,
	"project_channel_reader":             workspaceDelete,
	"project_folder":                     workspaceDelete,
	"project_member":                     workspaceDelete,
	"project_member_chat":                workspaceDelete,
	"project_subscriber":                 workspaceDelete,
	"project_resource":                   workspaceDelete,
	"qoder_session_cleanup":              workspaceDelete,
	"quick_action":                       workspaceDelete,
	"runtime_profile":                    workspaceDelete,
	"schema_migrations":                  workspaceDeleteKeep,
	"search_index_change":                workspaceDelete,
	"search_index_prune_mark":            workspaceDeleteKeep,
	"secret_finding":                     workspaceDelete,
	"secret_scan_setting":                workspaceDelete,
	"seat_capacity_outbox":               workspaceDeleteSettle,
	"site_counter":                       workspaceDeleteKeep,
	"skill":                              workspaceDelete,
	"skill_file":                         workspaceDelete,
	"skill_to_label":                     workspaceDelete,
	"skill_version":                      workspaceDelete,
	"squad":                              workspaceDelete,
	"squad_member":                       workspaceDelete,
	"sys_cron_executions":                workspaceDeleteKeep,
	"theme_store_download":               workspaceDeleteKeep, // per registry theme, not workspace-owned
	"task_context_receipt":               workspaceDelete,
	"runtime_rate_limit":                 workspaceDelete,
	"task_message":                       workspaceDelete,
	"chat_task_supplement":               workspaceDelete,
	"task_supplement":                    workspaceDelete,
	"task_supplement_capability":         workspaceDelete,
	"task_token":                         workspaceDelete,
	"task_usage":                         workspaceDelete,
	"task_usage_hourly":                  workspaceDelete,
	"task_usage_hourly_dirty":            workspaceDelete,
	"task_usage_hourly_rollup_state":     workspaceDeleteKeep,
	"user":                               workspaceDeleteKeep,
	"user_acquisition":                   workspaceDeleteKeep, // Account-scoped first-touch signup attribution; account deletion removes it.
	"user_composio_connection":           workspaceDelete,     // personal accounts made in the workspace; older rows have no workspace and stay
	"vcs_commit_status":                  workspaceDelete,
	"vcs_connection":                     workspaceDelete,
	"vcs_pull_request":                   workspaceDelete,
	"verification_code":                  workspaceDeleteKeep,
	"account_deletion":                   workspaceDeleteKeep, // Account-scoped deletion audit, not workspace-owned.
	"verification_code_lockout":          workspaceDeleteKeep,
	"verification_code_send":             workspaceDeleteKeep,
	"user_two_factor":                    workspaceDeleteKeep, // Account-scoped two-step verification; account deletion removes it.
	"two_factor_policy":                  workspaceDeleteKeep, // Account-scoped: protects the owner's machine in every workspace.
	"two_factor_policy_change":           workspaceDeleteKeep, // Account-scoped history of two_factor_policy; account deletion removes it.
	"two_factor_grant":                   workspaceDeleteKeep, // Account-scoped verification of a machine; account deletion removes it.
	"user_totp":                          workspaceDeleteKeep, // Account-scoped authenticator secret; account deletion removes it.
	"user_recovery_code":                 workspaceDeleteKeep, // Account-scoped recovery codes; account deletion removes them.
	"auth_login_challenge":               workspaceDeleteKeep, // Account-scoped pending sign-ins; account deletion removes them.
	"user_passkey":                       workspaceDeleteKeep, // Account-scoped passkeys; account deletion removes them.
	"user_passkey_ceremony":              workspaceDeleteKeep, // Account-scoped pending passkey ceremonies; account deletion removes them.
	"webhook_delivery":                   workspaceDelete,
	"wecom_install_session":              workspaceDelete,
	"weixin_login_session":               workspaceDelete,
	"weixin_account_state":               workspaceDelete,
	"workspace_composio_connection":      workspaceDelete,
	"remote_app_connection":              workspaceDelete, // team rows (owner_id = workspace) and personal rows made in the workspace
	"lark_app_connection":                workspaceDelete, // team rows (owner_id = workspace) and personal rows made in the workspace
	"remote_app_oauth_client":            workspaceDeleteKeep,
	"agent_app":                          workspaceDelete,
	"app_action_rule":                    workspaceDelete,
	"app_action_request":                 workspaceDelete,
	"app_tool_call":                      workspaceDelete,
	"app_tool_call_quota_period":         workspaceDelete,
	"issue_environment":                  workspaceDelete,
	"issue_environment_command":          workspaceDelete,
	"issue_environment_config":           workspaceDelete,
	"workspace_app_setting":              workspaceDelete,
	"app_tool_class_override":            workspaceDelete,
	"workspace":                          workspaceDelete,
	"workspace_invitation":               workspaceDelete,
	"workspace_share_link":               workspaceDelete,
}

func TestWorkspaceDeletionManifestCoversPublicSchema(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}

	rows, err := testPool.Query(context.Background(), `
SELECT tablename
FROM pg_tables
WHERE schemaname = 'public'
ORDER BY tablename
`)
	if err != nil {
		t.Fatalf("list public tables: %v", err)
	}
	defer rows.Close()

	actual := make(map[string]struct{}, len(workspaceDeletionManifest))
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatalf("scan public table: %v", err)
		}
		actual[table] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate public tables: %v", err)
	}

	var unclassified, missing []string
	for table := range actual {
		if _, ok := workspaceDeletionManifest[table]; !ok {
			unclassified = append(unclassified, table)
		}
	}
	for table := range workspaceDeletionManifest {
		if _, ok := actual[table]; !ok {
			missing = append(missing, table)
		}
	}
	sort.Strings(unclassified)
	sort.Strings(missing)
	if len(unclassified) > 0 || len(missing) > 0 {
		t.Fatalf("workspace deletion manifest drift: unclassified=%v missing=%v", unclassified, missing)
	}

	workspaceColumns, err := testPool.Query(context.Background(), `
SELECT table_name
FROM information_schema.columns
WHERE table_schema = 'public'
  AND column_name = 'workspace_id'
`)
	if err != nil {
		t.Fatalf("list workspace_id columns: %v", err)
	}
	defer workspaceColumns.Close()

	withWorkspaceID := make(map[string]struct{})
	for workspaceColumns.Next() {
		var table string
		if err := workspaceColumns.Scan(&table); err != nil {
			t.Fatalf("scan workspace_id table: %v", err)
		}
		withWorkspaceID[table] = struct{}{}
	}
	if err := workspaceColumns.Err(); err != nil {
		t.Fatalf("iterate workspace_id tables: %v", err)
	}

	for table, action := range workspaceDeletionManifest {
		_, hasWorkspaceID := withWorkspaceID[table]
		switch action {
		case workspaceDeleteKeep:
			if hasWorkspaceID {
				t.Errorf("KEEP table %s gained workspace_id; classify its teardown behavior", table)
			}
		case workspaceDeleteDetach, workspaceDeleteSettle:
			if !hasWorkspaceID {
				t.Errorf("%s table %s lost workspace_id; update its teardown selector", action, table)
			}
		}
	}
}
