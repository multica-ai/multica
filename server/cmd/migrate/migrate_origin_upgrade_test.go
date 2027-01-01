package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/migrations"
)

// historicalShareCRMOriginVersions match origin_compat_lint_test.go. They are
// repeated here because that list lives in the migrations package's tests.
var historicalShareCRMOriginVersions = []string{
	"649_issue_origin_sharecrm_chat",
	"650_issue_origin_sharecrm_chat_validate",
	"657_issue_origin_sharecrm_chat",
	"658_issue_origin_sharecrm_chat_validate",
	"661_issue_origin_sharecrm_chat",
	"662_issue_origin_sharecrm_chat_validate",
	"665_issue_origin_sharecrm_chat",
	"666_issue_origin_sharecrm_chat_validate",
	"673_issue_origin_sharecrm_chat",
	"674_issue_origin_sharecrm_chat_validate",
	"681_issue_origin_sharecrm_chat",
	"682_issue_origin_sharecrm_chat_validate",
	"683_issue_origin_sharecrm_chat",
	"684_issue_origin_sharecrm_chat_validate",
	"685_issue_origin_sharecrm_chat",
	"686_issue_origin_sharecrm_chat_validate",
	"695_issue_origin_sharecrm_chat",
	"696_issue_origin_sharecrm_chat_validate",
	"697_issue_origin_sharecrm_chat",
	"698_issue_origin_sharecrm_chat_validate",
	"703_issue_origin_sharecrm_chat",
	"704_issue_origin_sharecrm_chat_validate",
	"711_issue_origin_sharecrm_chat",
	"712_issue_origin_sharecrm_chat_validate",
	"732_issue_origin_sharecrm_chat",
	"733_issue_origin_sharecrm_chat_validate",
	"735_issue_origin_sharecrm_chat",
	"736_issue_origin_sharecrm_chat_validate",
	"743_issue_origin_sharecrm_chat",
	"744_issue_origin_sharecrm_chat_validate",
	"754_issue_origin_sharecrm_chat",
	"755_issue_origin_sharecrm_chat_validate",
	"756_issue_origin_sharecrm_chat",
	"757_issue_origin_sharecrm_chat_validate",
	"757_issue_origin_sharecrm_chat",
	"758_issue_origin_sharecrm_chat_validate",
	"762_issue_origin_sharecrm_chat",
	"763_issue_origin_sharecrm_chat_validate",
	"763_issue_origin_sharecrm_chat",
	"764_issue_origin_sharecrm_chat_validate",
	"764_issue_origin_sharecrm_chat",
	"765_issue_origin_sharecrm_chat_validate",
	"779_issue_origin_sharecrm_chat",
	"780_issue_origin_sharecrm_chat_validate",
	"781_issue_origin_sharecrm_chat",
	"782_issue_origin_sharecrm_chat_validate",
	"782_issue_origin_sharecrm_chat",
	"783_issue_origin_sharecrm_chat_validate",
	"783_issue_origin_sharecrm_chat",
	"784_issue_origin_sharecrm_chat_validate",
	"786_issue_origin_sharecrm_chat",
	"787_issue_origin_sharecrm_chat_validate",
	"791_issue_origin_sharecrm_chat",
	"792_issue_origin_sharecrm_chat_validate",
	"795_issue_origin_sharecrm_chat",
	"796_issue_origin_sharecrm_chat_validate",
	"807_issue_origin_sharecrm_chat",
	"808_issue_origin_sharecrm_chat_validate",
	"808_issue_origin_sharecrm_chat",
	"809_issue_origin_sharecrm_chat_validate",
	"814_issue_origin_sharecrm_chat",
	"815_issue_origin_sharecrm_chat_validate",
	"816_issue_origin_sharecrm_chat",
	"817_issue_origin_sharecrm_chat_validate",
	"819_issue_origin_sharecrm_chat",
	"820_issue_origin_sharecrm_chat_validate",
	"820_issue_origin_sharecrm_chat",
	"821_issue_origin_sharecrm_chat_validate",
	"824_issue_origin_sharecrm_chat",
	"825_issue_origin_sharecrm_chat_validate",
	"833_issue_origin_sharecrm_chat",
	"834_issue_origin_sharecrm_chat_validate",
	"839_issue_origin_sharecrm_chat",
	"840_issue_origin_sharecrm_chat_validate",
	"843_issue_origin_sharecrm_chat",
	"844_issue_origin_sharecrm_chat_validate",
	"858_issue_origin_sharecrm_chat",
	"859_issue_origin_sharecrm_chat_validate",
	"951_issue_origin_sharecrm_chat",
	"952_issue_origin_sharecrm_chat_validate",
	"966_issue_origin_sharecrm_chat",
	"967_issue_origin_sharecrm_chat_validate",
	"984_issue_origin_sharecrm_chat",
	"985_issue_origin_sharecrm_chat_validate",
	"989_issue_origin_sharecrm_chat",
	"990_issue_origin_sharecrm_chat_validate",
	"993_issue_origin_sharecrm_chat",
	"994_issue_origin_sharecrm_chat_validate",
	"1036_issue_origin_sharecrm_chat",
	"1037_issue_origin_sharecrm_chat_validate",
	"1046_issue_origin_sharecrm_chat",
	"1047_issue_origin_sharecrm_chat_validate",
}

// migrationsAfter742 are upstream 743-778, upstream pinned-comment files
// 779_comment_pinned_at, 780_comment_issue_pinned_idx, and
// 781_comment_pinned_at_validate, upstream 782_doc_position, upstream
// 783-785 nested project folders, upstream 786-790 issue notification
// cursors and the per-agent active task index, upstream 791-794 personal
// docs and git identity, upstream 795-807 personal access token scopes,
// MCP OAuth, comment actor source, and MCP call logs, upstream 808-813
// workspace and account cleanup indexes, plus upstream 814_lark_app_connection and
// 815_lark_app_connection_owner_ws_idx, plus upstream
// 816_channel_chat_session_binding_chat_idx,
// 817_lark_app_connection_workspace_idx, and
// 818_lark_app_connection_auth_version, plus upstream
// 819_cli_login_code, plus upstream
// 820_issue_wakeup_pr_conflicts_index,
// 821_task_usage_hourly_rollup_hour_range,
// 822_github_pr_open_draft_idx, and
// 823_github_pr_check_run_incomplete_idx, plus upstream
// 824_agent_active_name_unique_idx through
// 832_activity_log_status_changed_idx, plus upstream 833-838
// issue-delete indexes and the task_usage covering index, plus upstream
// 839_comment_agent_question, 840_comment_delegated_failure_unsettled_task_idx,
// 841_skill_visibility, and 842_issue_status_parks_agent, plus upstream
// 848-857 comment delivery, runtime rate-limit workspace index, autopilot
// schedule_changed_at, and nullable parks_agent, plus upstream 858-983
// secret scanning, unused-index drops, foreign-key drops, wakeup indexes,
// project workbench, the remaining small-aggregate foreign keys, and the
// activity indexes, plus upstream 984-988 Qoder session cleanup, V1
// sidebar preference, and comment reply actions, plus upstream 989-992
// Qoder cleanup workspace index, active session index, chat rolling
// summary, and storage cleanup preview index, plus upstream 993-1045
// remaining foreign-key drops, runtime unfinished index, pending report,
// quiet hours, project check-in instructions, project channels, quoted
// chat messages, two-step verification, passkeys, wakeup actors, unfinished
// issue-task index, project member chat, sidebar projects, layout tour,
// claim-rank indexes, inbox settlement times, sub-issue delivery events,
// issue status change time, unstaged blocker skip, and comment source-task
// index, plus the ShareCRM pair this release ships (900001/900002). Recorded-key upgrades skip them while
// building the previous schema, so the upgrade step is what applies them.
// A database that already recorded 743_issue_origin_sharecrm_chat still runs
// 743_issue_blocker, one
// that recorded 754_issue_origin_sharecrm_chat still runs
// 754_issue_stage_blockers_skip_top_level, one that recorded
// 756_issue_origin_sharecrm_chat still runs 756_task_transcript_purge, one
// that recorded 757_issue_origin_sharecrm_chat still runs
// 757_verification_code_hash_and_lockout, one that recorded
// 762_issue_origin_sharecrm_chat still runs 762_issue_blocker_stage_covers_manual,
// and one that recorded 763_issue_origin_sharecrm_chat still runs
// 763_workspace_object_purge, and one that recorded
// 824_issue_origin_sharecrm_chat still runs
// 824_agent_active_name_unique_idx: the ledger key is the whole filename.
var migrationsAfter742 = []string{
	"743_issue_blocker",
	"744_issue_blocker_unique",
	"745_issue_blocker_reverse",
	"746_issue_blocker_rules",
	"747_squad_handoff_mode",
	"748_app_tool_call_quota_period",
	"749_app_tool_call_quota_period_scope_idx",
	"750_app_tool_call_quota_columns",
	"751_app_tool_call_workspace_metered_idx",
	"752_doc_comment_agent_runs",
	"753_agent_task_queue_doc_idx",
	"754_issue_stage_blockers_skip_top_level",
	"755_task_usage_hourly_rollup_hour_key",
	"756_task_transcript_purge",
	"757_verification_code_hash_and_lockout",
	"758_verification_code_lockout_email_idx",
	"759_agent_secret_sealed_columns",
	"760_data_encryption_key",
	"761_agent_tool_details_visibility",
	"762_issue_blocker_stage_covers_manual",
	"763_workspace_object_purge",
	"764_account_deletion",
	"765_account_deletion_user_idx",
	"766_account_deletion_due_idx",
	"767_agent_task_queue_cancelled_by_idx",
	"768_workspace_deletion_pending",
	"769_agent_task_first_dispatched_at",
	"770_task_token_user_idx",
	"771_daemon_token_owner_idx",
	"772_cloud_agent_connection_owner_idx",
	"773_issue_unread_user_idx",
	"774_pinned_item_user_idx",
	"775_notification_preference_user_idx",
	"776_member_search_access_user_idx",
	"777_plugin_storage_user_scope_idx",
	"778_chat_pinned_agent_user_idx",
	"779_comment_pinned_at",
	"780_comment_issue_pinned_idx",
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// migrationsAfter753 are the files after the 754/755 ShareCRM tip: upstream
// 754-778, including 756_task_transcript_purge and
// 762_issue_blocker_stage_covers_manual, upstream 779_comment_pinned_at and
// 780_comment_issue_pinned_idx, plus the ShareCRM pair this release ships
// (900001/900002).
var migrationsAfter753 = []string{
	"754_issue_stage_blockers_skip_top_level",
	"755_task_usage_hourly_rollup_hour_key",
	"756_task_transcript_purge",
	"757_verification_code_hash_and_lockout",
	"758_verification_code_lockout_email_idx",
	"759_agent_secret_sealed_columns",
	"760_data_encryption_key",
	"761_agent_tool_details_visibility",
	"762_issue_blocker_stage_covers_manual",
	"763_workspace_object_purge",
	"764_account_deletion",
	"765_account_deletion_user_idx",
	"766_account_deletion_due_idx",
	"767_agent_task_queue_cancelled_by_idx",
	"768_workspace_deletion_pending",
	"769_agent_task_first_dispatched_at",
	"770_task_token_user_idx",
	"771_daemon_token_owner_idx",
	"772_cloud_agent_connection_owner_idx",
	"773_issue_unread_user_idx",
	"774_pinned_item_user_idx",
	"775_notification_preference_user_idx",
	"776_member_search_access_user_idx",
	"777_plugin_storage_user_scope_idx",
	"778_chat_pinned_agent_user_idx",
	"779_comment_pinned_at",
	"780_comment_issue_pinned_idx",
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// migrationsAfter755 are the files after the ShareCRM tip recorded as 756/757.
// Upstream reused 756 for the run-log purge, 757-761 for auth hardening, and
// 762 for the stage-covered blocker view. 900001/900002 are the ShareCRM pair this
// release ships.
var migrationsAfter755 = []string{
	"756_task_transcript_purge",
	"757_verification_code_hash_and_lockout",
	"758_verification_code_lockout_email_idx",
	"759_agent_secret_sealed_columns",
	"760_data_encryption_key",
	"761_agent_tool_details_visibility",
	"762_issue_blocker_stage_covers_manual",
	"763_workspace_object_purge",
	"764_account_deletion",
	"765_account_deletion_user_idx",
	"766_account_deletion_due_idx",
	"767_agent_task_queue_cancelled_by_idx",
	"768_workspace_deletion_pending",
	"769_agent_task_first_dispatched_at",
	"770_task_token_user_idx",
	"771_daemon_token_owner_idx",
	"772_cloud_agent_connection_owner_idx",
	"773_issue_unread_user_idx",
	"774_pinned_item_user_idx",
	"775_notification_preference_user_idx",
	"776_member_search_access_user_idx",
	"777_plugin_storage_user_scope_idx",
	"778_chat_pinned_agent_user_idx",
	"779_comment_pinned_at",
	"780_comment_issue_pinned_idx",
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// migrationsAfter756 are the files after the previous ShareCRM tip (upstream
// through 756, ShareCRM recorded as 757/758). Upstream reused 757-761 for
// verification lockout, sealed agent secrets, the data-encryption key, and
// tool-detail visibility, and 762 for the stage-covered blocker view.
// Upstream 779/780 pin comments and 781 validates comment_pinned_consistency. 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter756 = []string{
	"757_verification_code_hash_and_lockout",
	"758_verification_code_lockout_email_idx",
	"759_agent_secret_sealed_columns",
	"760_data_encryption_key",
	"761_agent_tool_details_visibility",
	"762_issue_blocker_stage_covers_manual",
	"763_workspace_object_purge",
	"764_account_deletion",
	"765_account_deletion_user_idx",
	"766_account_deletion_due_idx",
	"767_agent_task_queue_cancelled_by_idx",
	"768_workspace_deletion_pending",
	"769_agent_task_first_dispatched_at",
	"770_task_token_user_idx",
	"771_daemon_token_owner_idx",
	"772_cloud_agent_connection_owner_idx",
	"773_issue_unread_user_idx",
	"774_pinned_item_user_idx",
	"775_notification_preference_user_idx",
	"776_member_search_access_user_idx",
	"777_plugin_storage_user_scope_idx",
	"778_chat_pinned_agent_user_idx",
	"779_comment_pinned_at",
	"780_comment_issue_pinned_idx",
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// migrationsAfter761 are the files after the PR #59 ShareCRM tip: upstream
// through 761, ShareCRM recorded as 762/763. Upstream reused 762 for
// effective_issue_blocker stage coverage and 763 for workspace_object_purge.
// Upstream 779/780 pin comments and 781 validates comment_pinned_consistency. 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter761 = []string{
	"762_issue_blocker_stage_covers_manual",
	"763_workspace_object_purge",
	"764_account_deletion",
	"765_account_deletion_user_idx",
	"766_account_deletion_due_idx",
	"767_agent_task_queue_cancelled_by_idx",
	"768_workspace_deletion_pending",
	"769_agent_task_first_dispatched_at",
	"770_task_token_user_idx",
	"771_daemon_token_owner_idx",
	"772_cloud_agent_connection_owner_idx",
	"773_issue_unread_user_idx",
	"774_pinned_item_user_idx",
	"775_notification_preference_user_idx",
	"776_member_search_access_user_idx",
	"777_plugin_storage_user_scope_idx",
	"778_chat_pinned_agent_user_idx",
	"779_comment_pinned_at",
	"780_comment_issue_pinned_idx",
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// migrationsAfter762 are the files after the previous ShareCRM tip (PR #60):
// upstream through 762, ShareCRM recorded as 763/764. Upstream reused 763 for
// workspace_object_purge. Upstream 779/780 pin comments and 781 validates comment_pinned_consistency. 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter762 = []string{
	"763_workspace_object_purge",
	"764_account_deletion",
	"765_account_deletion_user_idx",
	"766_account_deletion_due_idx",
	"767_agent_task_queue_cancelled_by_idx",
	"768_workspace_deletion_pending",
	"769_agent_task_first_dispatched_at",
	"770_task_token_user_idx",
	"771_daemon_token_owner_idx",
	"772_cloud_agent_connection_owner_idx",
	"773_issue_unread_user_idx",
	"774_pinned_item_user_idx",
	"775_notification_preference_user_idx",
	"776_member_search_access_user_idx",
	"777_plugin_storage_user_scope_idx",
	"778_chat_pinned_agent_user_idx",
	"779_comment_pinned_at",
	"780_comment_issue_pinned_idx",
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// migrationsAfter763 are the files after the previous ShareCRM tip: upstream
// through 763, ShareCRM recorded as 764_issue_origin_sharecrm_chat /
// 765_issue_origin_sharecrm_chat_validate. Upstream reused 764-778 for
// account deletion, its lookup indexes, workspace.deletion_pending_at, and
// agent_task_queue.first_dispatched_at. 900001/900002 are the ShareCRM pair this
// release ships.
var migrationsAfter763 = []string{
	"764_account_deletion",
	"765_account_deletion_user_idx",
	"766_account_deletion_due_idx",
	"767_agent_task_queue_cancelled_by_idx",
	"768_workspace_deletion_pending",
	"769_agent_task_first_dispatched_at",
	"770_task_token_user_idx",
	"771_daemon_token_owner_idx",
	"772_cloud_agent_connection_owner_idx",
	"773_issue_unread_user_idx",
	"774_pinned_item_user_idx",
	"775_notification_preference_user_idx",
	"776_member_search_access_user_idx",
	"777_plugin_storage_user_scope_idx",
	"778_chat_pinned_agent_user_idx",
	"779_comment_pinned_at",
	"780_comment_issue_pinned_idx",
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

func TestIssueOriginUpgradeLedgerPaths(t *testing.T) {
	if testing.Short() {
		t.Skip("postgres upgrade regression")
	}
	cases := []struct {
		name    string
		ledger  []string
		prepare func(t *testing.T, ctx context.Context, pool *pgxpool.Pool)
	}{
		{
			name:   "deployed_665_666",
			ledger: []string{"665_issue_origin_sharecrm_chat", "666_issue_origin_sharecrm_chat_validate"},
			prepare: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
				prepareShareCRMIssue(t, ctx, pool, true)
			},
		},
		{
			name:   "historical_649_650_only",
			ledger: []string{"649_issue_origin_sharecrm_chat", "650_issue_origin_sharecrm_chat_validate"},
			prepare: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
				prepareShareCRMIssue(t, ctx, pool, true)
			},
		},
		{
			name:   "every_historical_filename",
			ledger: historicalShareCRMOriginVersions,
			prepare: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
				prepareShareCRMIssue(t, ctx, pool, true)
			},
		},
		{
			name:   "widen_recorded_validate_not",
			ledger: []string{"661_issue_origin_sharecrm_chat"},
			prepare: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
				prepareShareCRMIssue(t, ctx, pool, false)
			},
		},
		{
			name: "upstream_weixin_already_validated",
			ledger: []string{
				"667_issue_origin_weixin_chat",
				"668_issue_origin_weixin_chat_validate",
			},
			prepare: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
				prepareWeixinOnlyIssue(t, ctx, pool)
			},
		},
		{
			name: "shipped_673_674_sharecrm",
			ledger: []string{
				"673_issue_origin_sharecrm_chat",
				"674_issue_origin_sharecrm_chat_validate",
			},
			prepare: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
				prepareShareCRMIssue(t, ctx, pool, true)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, pool, schema := newOriginSandbox(t)
			tc.prepare(t, ctx, pool)
			insertLedger(t, ctx, pool, tc.ledger)
			before := snapshotOrigins(t, ctx, pool)
			runOriginMigrations(t, ctx, pool, schema)
			assertOriginsKept(t, ctx, pool, before)
			assertNewChannelWrites(t, ctx, pool)
			for _, version := range tc.ledger {
				assertLedger(t, ctx, pool, version, true)
			}
			oid := originConstraintOID(t, ctx, pool)
			runOriginMigrations(t, ctx, pool, schema)
			if got := originConstraintOID(t, ctx, pool); got != oid {
				t.Fatalf("second migrate rebuilt the origin check: oid %d -> %d", oid, got)
			}
			assertOriginsKept(t, ctx, pool, before)
			assertValidatedChannelOrigins(t, ctx, pool)
		})
	}
}

func TestStuckAtUpstream667RecoversOnNextMigrate(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat'
			))
			NOT VALID
	`); err != nil {
		t.Fatal(err)
	}
	var rejected bool
	if _, err := pool.Exec(ctx, `INSERT INTO issue (id, origin_type) VALUES ('00000000-0000-4000-8000-000000000099', 'sharecrm_chat')`); err == nil {
		t.Fatal("sharecrm_chat insert succeeded under the already-committed weixin-only check")
	} else {
		rejected = true
	}
	if !rejected {
		t.Fatal("expected the stuck check to reject sharecrm_chat")
	}
	before := snapshotOrigins(t, ctx, pool)
	insertLedger(t, ctx, pool, append(append([]string{}, historicalShareCRMOriginVersions...), "667_issue_origin_weixin_chat"))

	runOriginMigrations(t, ctx, pool, schema)
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertLedger(t, ctx, pool, "667_issue_origin_weixin_chat", true)
	assertLedger(t, ctx, pool, "668_issue_origin_weixin_chat_validate", true)
	for _, version := range historicalShareCRMOriginVersions {
		assertLedger(t, ctx, pool, version, true)
	}
	if !originListContains(t, ctx, pool, "custom_origin") || !originListContains(t, ctx, pool, "weird'origin") {
		t.Fatal("recovery dropped an origin that still had rows")
	}
}

func TestEmptyDatabaseUpgradeAllowsChannelOriginsAndIsIdempotent(t *testing.T) {
	admin := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	name := fmt.Sprintf("origin_empty_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer dropCancel()
		_, _ = admin.Exec(dropCtx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name)
		_, _ = admin.Exec(dropCtx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize())
	})

	pool := openPoolURL(t, databaseURLFor(t, name))
	files, err := migrations.Files("up")
	if err != nil {
		t.Fatal(err)
	}
	options := runOptions{
		Direction:             "up",
		Files:                 files,
		SchemaMigrationsTable: "schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
		Conditions:            conditionsForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("empty database upgrade: %v", err)
	}
	assertValidatedChannelOrigins(t, ctx, pool)
	insertChannelIssue(t, ctx, pool, "sharecrm_chat")
	insertChannelIssue(t, ctx, pool, "weixin_chat")
	assertLedger(t, ctx, pool, "673_runtime_rate_limit", true)
	assertLedger(t, ctx, pool, "665_runtime_rate_limit", false)
	assertLedger(t, ctx, pool, "675_runtime_rate_limit", false)
	assertLedger(t, ctx, pool, "681_project_folder", true)
	assertLedger(t, ctx, pool, "682_project_folder_name_idx", true)
	assertLedger(t, ctx, pool, "683_entitlement_feature_attempt", true)
	assertLedger(t, ctx, pool, "684_entitlement_feature_attempt_scope_idx", true)
	assertLedger(t, ctx, pool, "697_autopilot_run_idempotency_key", true)
	assertLedger(t, ctx, pool, "698_autopilot_run_idempotency_key_idx", true)
	assertLedger(t, ctx, pool, "699_member_guest_role", true)
	assertLedger(t, ctx, pool, "700_member_search_access", true)
	assertLedger(t, ctx, pool, "701_member_search_access_pkey_index", true)
	assertLedger(t, ctx, pool, "702_member_search_access_pkey", true)
	assertLedger(t, ctx, pool, "703_doc_comment", true)
	assertLedger(t, ctx, pool, "704_doc_comment_pkey_index", true)
	assertLedger(t, ctx, pool, "705_doc_comment_pkey", true)
	assertLedger(t, ctx, pool, "706_doc_comment_doc_idx", true)
	assertLedger(t, ctx, pool, "707_doc_comment_workspace_idx", true)
	assertLedger(t, ctx, pool, "708_attachment_workspace_size_idx", true)
	assertLedger(t, ctx, pool, "709_drop_attachment_workspace_index", true)
	assertLedger(t, ctx, pool, "710_autopilot_quota_limit_notice", true)
	for _, version := range migrationsAfter742 {
		assertLedger(t, ctx, pool, version, true)
	}
	assertLedger(t, ctx, pool, "743_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "744_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "754_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "755_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "762_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "763_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "763_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "764_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "764_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "765_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "779_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "780_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "781_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "782_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "782_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "783_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "783_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "784_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "786_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "787_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "791_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "792_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "795_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "796_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "807_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "808_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "808_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "809_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "814_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "815_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "819_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "820_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "820_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "821_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "824_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "825_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "833_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "834_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "839_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "840_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "735_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "736_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "735_task_usage_hourly_squad_col", true)
	assertLedger(t, ctx, pool, "736_task_usage_hourly_squad_uq_idx", true)
	assertLedger(t, ctx, pool, "737_task_usage_hourly_dirty_squad_uq_idx", true)
	assertLedger(t, ctx, pool, "738_task_usage_hourly_workspace_squad_idx", true)
	assertLedger(t, ctx, pool, "739_task_usage_hourly_squad_pipeline", true)
	assertLedger(t, ctx, pool, "740_task_usage_hourly_drop_legacy_key", true)
	assertLedger(t, ctx, pool, "741_task_usage_hourly_dirty_drop_legacy_key", true)
	assertLedger(t, ctx, pool, "742_task_usage_hourly_squad_rollback_merge", true)
	assertLedger(t, ctx, pool, "732_comment_idempotency_receipt", true)
	assertLedger(t, ctx, pool, "733_comment_idempotency_receipt_key", true)
	assertLedger(t, ctx, pool, "734_comment_idempotency_receipt_created", true)
	assertLedger(t, ctx, pool, "732_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "733_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "703_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "704_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "697_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "698_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "695_inbox_item_returned_at", true)
	assertLedger(t, ctx, pool, "696_inbox_item_active_shown_idx", true)
	assertLedger(t, ctx, pool, "695_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "696_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "685_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "686_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "683_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "684_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "681_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "682_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "665_weixin_state", true)
	assertLedger(t, ctx, pool, "685_docs", true)
	assertLedger(t, ctx, pool, "686_doc_folder_pkey_index", true)
	assertLedger(t, ctx, pool, "689_doc_pkey", true)
	assertLedger(t, ctx, pool, "694_doc_version_workspace_idx", true)
	assertIndexValid(t, ctx, pool, "idx_inbox_active_shown")
	assertIndexValid(t, ctx, pool, "uq_autopilot_run_idempotency_key")
	assertRelation(t, ctx, pool, "member_search_access")
	assertIndexValid(t, ctx, pool, "member_search_access_pkey")
	var hasReturnedAt bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'inbox_item'
			  AND column_name = 'returned_at'
		)
	`).Scan(&hasReturnedAt); err != nil || !hasReturnedAt {
		t.Fatalf("inbox_item.returned_at present = %t, error = %v", hasReturnedAt, err)
	}
	assertRelation(t, ctx, pool, "runtime_rate_limit")
	assertRelation(t, ctx, pool, "doc")
	assertRelation(t, ctx, pool, "doc_folder")
	assertRelation(t, ctx, pool, "doc_version")
	assertIndexValid(t, ctx, pool, "doc_pkey")
	assertIndexValid(t, ctx, pool, "doc_version_workspace_idx")
	assertRelation(t, ctx, pool, "doc_comment")
	assertIndexValid(t, ctx, pool, "doc_comment_pkey")
	assertIndexValid(t, ctx, pool, "doc_comment_doc_idx")
	assertIndexValid(t, ctx, pool, "doc_comment_workspace_idx")
	assertIndexValid(t, ctx, pool, "idx_attachment_workspace_size")
	assertIndexAbsent(t, ctx, pool, "idx_attachment_workspace")
	var hasNotifiedLimit bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'autopilot_quota_period'
			  AND column_name = 'rejection_notified_limit'
		)
	`).Scan(&hasNotifiedLimit); err != nil || !hasNotifiedLimit {
		t.Fatalf("autopilot_quota_period.rejection_notified_limit present = %t, error = %v", hasNotifiedLimit, err)
	}
	assertRelation(t, ctx, pool, "weixin_login_session")
	assertRelation(t, ctx, pool, "project_folder")
	assertRelation(t, ctx, pool, "entitlement_feature_attempt")
	assertIndexValid(t, ctx, pool, "uq_entitlement_feature_attempt_scope")
	assertRelation(t, ctx, pool, "comment_idempotency_receipt")
	assertIndexValid(t, ctx, pool, "uq_comment_idempotency_receipt_key")
	assertIndexValid(t, ctx, pool, "idx_comment_idempotency_receipt_created")
	assertSquadUsageShape(t, ctx, pool)
	assertBlockerAndQuotaShape(t, ctx, pool)
	assertStageBlockerSkipAndUsageRollup(t, ctx, pool)
	assertAccountDeletionShape(t, ctx, pool)
	assertPinnedCommentShape(t, ctx, pool)
	assertDocPositionColumns(t, ctx, pool)
	assertNestedProjectFolders(t, ctx, pool)
	assertNotifyCursorAndActiveTaskIndex(t, ctx, pool)
	assertPersonalDocsAndGitIdentity(t, ctx, pool)
	assertScopedTokensMCPAndCallLog(t, ctx, pool)
	assertRelation(t, ctx, pool, "lark_app_connection")
	assertIndexValid(t, ctx, pool, "uq_lark_app_connection_owner_ws")
	assertIndexValid(t, ctx, pool, "idx_channel_chat_session_binding_chat")
	assertIndexValid(t, ctx, pool, "idx_lark_app_connection_workspace")
	var hasAuthVersion bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'lark_app_connection'
			  AND column_name = 'auth_version'
		)
	`).Scan(&hasAuthVersion); err != nil || !hasAuthVersion {
		t.Fatalf("lark_app_connection.auth_version present = %t, error = %v", hasAuthVersion, err)
	}
	assertRelation(t, ctx, pool, "cli_login_code")
	assertIndexValid(t, ctx, pool, "idx_issue_wakeup_pr_conflicts_issue")
	assertIndexValid(t, ctx, pool, "idx_github_pull_request_open_draft")
	assertIndexValid(t, ctx, pool, "idx_github_pull_request_check_run_incomplete")
	assertIndexValid(t, ctx, pool, "agent_workspace_active_name_unique")
	assertIndexAbsent(t, ctx, pool, "agent_workspace_name_unique")
	var hasConsumedAt bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'cli_login_code'
			  AND column_name = 'consumed_at'
		)
	`).Scan(&hasConsumedAt); err != nil || !hasConsumedAt {
		t.Fatalf("cli_login_code.consumed_at present = %t, error = %v", hasConsumedAt, err)
	}
	assertIndexValid(t, ctx, pool, "idx_cli_login_code_challenge")
	assertIndexValid(t, ctx, pool, "idx_cli_login_code_user")
	assertIndexValid(t, ctx, pool, "idx_cli_login_code_unredeemed_expires")
	assertIndexValid(t, ctx, pool, "idx_cli_login_code_consumed")
	assertIndexValid(t, ctx, pool, "idx_activity_log_status_changed")
	assertIndexValid(t, ctx, pool, "idx_task_supplement_capability_issue")
	assertIndexValid(t, ctx, pool, "idx_task_supplement_issue")
	assertIndexValid(t, ctx, pool, "idx_issue_unread_issue")
	assertIndexValid(t, ctx, pool, "idx_issue_child_event_child")
	assertIndexValid(t, ctx, pool, "idx_issue_child_event_parent")
	assertIndexValid(t, ctx, pool, "idx_task_usage_task_covering")
	assertQuestionSkillAndParkedStatus(t, ctx, pool)

	var before int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	oid := originConstraintOID(t, ctx, pool)
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var after int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("second migrate recorded %d versions, had %d", after, before)
	}
	if got := originConstraintOID(t, ctx, pool); got != oid {
		t.Fatalf("second migrate rebuilt the origin check: oid %d -> %d", oid, got)
	}
	assertValidatedChannelOrigins(t, ctx, pool)
	assertUniqueLedgerPrefixes(t, ctx, pool)
	var sharecrmRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE origin_type = 'sharecrm_chat'`).Scan(&sharecrmRows); err != nil || sharecrmRows != 1 {
		t.Fatalf("sharecrm_chat rows = %d, error = %v", sharecrmRows, err)
	}
}

func TestCurrentShareCRMReleaseUpgradesWithoutRebuildingRateLimit(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		CREATE TABLE runtime_rate_limit (
			runtime_id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			snapshot JSONB NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		INSERT INTO runtime_rate_limit (runtime_id, workspace_id, snapshot, observed_at)
		VALUES ('00000000-0000-4000-8000-000000000041', '00000000-0000-4000-8000-000000000042', '{"kept":true}', now())
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, append(append([]string{}, historicalShareCRMOriginVersions...),
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"675_runtime_rate_limit",
	))
	var originalOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&originalOID); err != nil {
		t.Fatal(err)
	}
	before := snapshotOrigins(t, ctx, pool)
	files := realMigrationFiles(t, []string{
		"673_runtime_rate_limit",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	}, "up")
	options := runOptions{
		Direction: "up", Files: files,
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("second up: %v", err)
	}
	var currentOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&currentOID); err != nil {
		t.Fatal(err)
	}
	if currentOID != originalOID {
		t.Fatal("upgrade rebuilt runtime_rate_limit already recorded as 675_runtime_rate_limit")
	}
	var snapshots int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM runtime_rate_limit`).Scan(&snapshots); err != nil || snapshots != 1 {
		t.Fatalf("snapshots = %d, error = %v", snapshots, err)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertLedger(t, ctx, pool, "675_runtime_rate_limit", true)
	assertLedger(t, ctx, pool, "673_runtime_rate_limit", true)
	assertLedger(t, ctx, pool, "673_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "674_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "681_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "682_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "683_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "684_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "703_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "704_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "743_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "744_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "824_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "825_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "839_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "840_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "843_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "844_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "858_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "859_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "951_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "952_issue_origin_sharecrm_chat_validate", true)
	assertLedger(t, ctx, pool, "900001_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "900002_issue_origin_sharecrm_chat_validate", true)
}

func TestPreSyncShareCRMSchemaUpgradesThroughProjectFolders(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			));
		CREATE TABLE project (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL
		);
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, append(append([]string{}, historicalShareCRMOriginVersions...),
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
	))
	before := snapshotOrigins(t, ctx, pool)
	oid := originConstraintOID(t, ctx, pool)
	files := realMigrationFiles(t, []string{
		"681_project_folder",
		"682_project_folder_name_idx",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	}, "up")
	options := runOptions{
		Direction: "up", Files: files,
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("second up: %v", err)
	}
	if got := originConstraintOID(t, ctx, pool); got != oid {
		t.Fatalf("upgrade rebuilt an origin check that already allowed sharecrm_chat: oid %d -> %d", oid, got)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertRelation(t, ctx, pool, "project_folder")
	var folderID bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'project'
			  AND column_name = 'folder_id'
		)
	`).Scan(&folderID); err != nil || !folderID {
		t.Fatalf("project.folder_id present = %t, error = %v", folderID, err)
	}
	var indexValid bool
	if err := pool.QueryRow(ctx, `
		SELECT i.indisvalid
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema()
		  AND c.relname = 'uq_project_folder_workspace_name'
	`).Scan(&indexValid); err != nil || !indexValid {
		t.Fatalf("project folder name index valid = %t, error = %v", indexValid, err)
	}
	for _, version := range []string{
		"681_issue_origin_sharecrm_chat",
		"682_issue_origin_sharecrm_chat_validate",
		"681_project_folder",
		"682_project_folder_name_idx",
		"683_issue_origin_sharecrm_chat",
		"684_issue_origin_sharecrm_chat_validate",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	} {
		assertLedger(t, ctx, pool, version, true)
	}
}

func TestRetiredShareCRMWidenValidatesOnNextMigrate(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, false)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			))
			NOT VALID
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, []string{
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"681_issue_origin_sharecrm_chat",
	})
	before := snapshotOrigins(t, ctx, pool)
	if err := runMigrations(ctx, pool, runOptions{
		Direction: "up",
		Files: realMigrationFiles(t, []string{
			"900001_issue_origin_sharecrm_chat",
			"900002_issue_origin_sharecrm_chat_validate",
		}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
	}); err != nil {
		t.Fatal(err)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertLedger(t, ctx, pool, "681_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "682_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "683_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "684_issue_origin_sharecrm_chat_validate", false)
	assertLedger(t, ctx, pool, "900001_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "900002_issue_origin_sharecrm_chat_validate", true)
}

func TestMorningShareCRMSchemaUpgradesThroughEntitlement(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			));
		CREATE TABLE runtime_rate_limit (
			runtime_id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			snapshot JSONB NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		INSERT INTO runtime_rate_limit (runtime_id, workspace_id, snapshot, observed_at)
		VALUES ('00000000-0000-4000-8000-000000000051', '00000000-0000-4000-8000-000000000052', '{"kept":true}', now());
		CREATE TABLE project (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL
		);
		CREATE TABLE project_folder (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			name TEXT NOT NULL
		);
		ALTER TABLE project ADD COLUMN folder_id UUID;
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, append(append([]string{}, historicalShareCRMOriginVersions...),
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"675_runtime_rate_limit",
		"681_project_folder",
		"682_project_folder_name_idx",
	))
	var originalRateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&originalRateOID); err != nil {
		t.Fatal(err)
	}
	before := snapshotOrigins(t, ctx, pool)
	originOID := originConstraintOID(t, ctx, pool)
	files := realMigrationFiles(t, []string{
		"683_entitlement_feature_attempt",
		"684_entitlement_feature_attempt_scope_idx",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	}, "up")
	options := runOptions{
		Direction: "up", Files: files,
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("second up: %v", err)
	}
	var currentRateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&currentRateOID); err != nil {
		t.Fatal(err)
	}
	if currentRateOID != originalRateOID {
		t.Fatal("upgrade rebuilt runtime_rate_limit on a database that already had ShareCRM 683/684")
	}
	var snapshots int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM runtime_rate_limit`).Scan(&snapshots); err != nil || snapshots != 1 {
		t.Fatalf("snapshots = %d, error = %v", snapshots, err)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("upgrade rebuilt an origin check that already allowed sharecrm_chat: oid %d -> %d", originOID, got)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertRelation(t, ctx, pool, "entitlement_feature_attempt")
	assertIndexValid(t, ctx, pool, "uq_entitlement_feature_attempt_scope")
	for _, version := range []string{
		"683_issue_origin_sharecrm_chat",
		"684_issue_origin_sharecrm_chat_validate",
		"683_entitlement_feature_attempt",
		"684_entitlement_feature_attempt_scope_idx",
		"685_issue_origin_sharecrm_chat",
		"686_issue_origin_sharecrm_chat_validate",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	} {
		assertLedger(t, ctx, pool, version, true)
	}
}

// TestShareCRM685686UpgradesThroughDocs is a database already at the previous
// fork tip: ShareCRM origin filenames 685/686 are recorded, the origin check
// is validated, and runtime_rate_limit keeps its OID and row. This merge
// records upstream docs 685-694 and inbox 695/696 under different filenames
// and re-applies the ShareCRM widen as 900001/900002 without swapping the check.
// Inbox migrations run while sharecrm_chat rows and new writes still succeed.
func TestShareCRM685686UpgradesThroughDocs(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			));
		CREATE TABLE runtime_rate_limit (
			runtime_id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			snapshot JSONB NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		INSERT INTO runtime_rate_limit (runtime_id, workspace_id, snapshot, observed_at)
		VALUES ('00000000-0000-4000-8000-000000000061', '00000000-0000-4000-8000-000000000062', '{"kept":true}', now());
		CREATE TABLE inbox_item (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			recipient_type TEXT NOT NULL,
			recipient_id UUID NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			archived BOOLEAN NOT NULL DEFAULT false
		);
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, append(append([]string{}, historicalShareCRMOriginVersions...),
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"673_runtime_rate_limit",
		"683_entitlement_feature_attempt",
		"684_entitlement_feature_attempt_scope_idx",
	))
	var originalRateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&originalRateOID); err != nil {
		t.Fatal(err)
	}
	before := snapshotOrigins(t, ctx, pool)
	originOID := originConstraintOID(t, ctx, pool)
	files := realMigrationFiles(t, []string{
		"685_docs",
		"686_doc_folder_pkey_index",
		"687_doc_folder_pkey",
		"688_doc_pkey_index",
		"689_doc_pkey",
		"690_doc_version_pkey_index",
		"691_doc_version_pkey",
		"692_doc_folder_workspace_idx",
		"693_doc_workspace_idx",
		"694_doc_version_workspace_idx",
		"695_inbox_item_returned_at",
		"696_inbox_item_active_shown_idx",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	}, "up")
	options := runOptions{
		Direction: "up", Files: files,
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("second up: %v", err)
	}
	var currentRateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&currentRateOID); err != nil {
		t.Fatal(err)
	}
	if currentRateOID != originalRateOID {
		t.Fatal("upgrade rebuilt runtime_rate_limit on a database already at ShareCRM 685/686")
	}
	var snapshots int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM runtime_rate_limit WHERE snapshot->>'kept' = 'true'`).Scan(&snapshots); err != nil || snapshots != 1 {
		t.Fatalf("kept snapshots = %d, error = %v", snapshots, err)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("upgrade rebuilt an origin check that already allowed sharecrm_chat: oid %d -> %d", originOID, got)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertRelation(t, ctx, pool, "doc")
	assertRelation(t, ctx, pool, "doc_folder")
	assertRelation(t, ctx, pool, "doc_version")
	assertIndexValid(t, ctx, pool, "doc_pkey")
	assertIndexValid(t, ctx, pool, "doc_version_workspace_idx")
	assertIndexValid(t, ctx, pool, "idx_inbox_active_shown")
	for _, version := range []string{
		"685_issue_origin_sharecrm_chat",
		"686_issue_origin_sharecrm_chat_validate",
		"695_issue_origin_sharecrm_chat",
		"696_issue_origin_sharecrm_chat_validate",
		"685_docs",
		"686_doc_folder_pkey_index",
		"694_doc_version_workspace_idx",
		"695_inbox_item_returned_at",
		"696_inbox_item_active_shown_idx",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
		"673_runtime_rate_limit",
	} {
		assertLedger(t, ctx, pool, version, true)
	}
}

// TestShareCRM695696UpgradesThroughInbox is this morning's fork tip. ShareCRM
// origin filenames 695/696 are already recorded and the origin check is
// validated. Upstream inbox migrations now use 695/696, so they must run
// while existing sharecrm_chat rows and new ShareCRM writes still succeed.
// The renamed tail 900001/900002 records itself and does not swap that check.
func TestShareCRM695696UpgradesThroughInbox(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			));
		CREATE TABLE inbox_item (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			recipient_type TEXT NOT NULL,
			recipient_id UUID NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			archived BOOLEAN NOT NULL DEFAULT false
		);
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, append(append([]string{}, historicalShareCRMOriginVersions...),
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"685_docs",
		"686_doc_folder_pkey_index",
		"687_doc_folder_pkey",
		"688_doc_pkey_index",
		"689_doc_pkey",
		"690_doc_version_pkey_index",
		"691_doc_version_pkey",
		"692_doc_folder_workspace_idx",
		"693_doc_workspace_idx",
		"694_doc_version_workspace_idx",
	))
	before := snapshotOrigins(t, ctx, pool)
	originOID := originConstraintOID(t, ctx, pool)
	inbox := runOptions{
		Direction: "up",
		Files: realMigrationFiles(t, []string{
			"695_inbox_item_returned_at",
			"696_inbox_item_active_shown_idx",
		}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, inbox); err != nil {
		t.Fatal(err)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("inbox migrations rebuilt the origin check: oid %d -> %d", originOID, got)
	}
	assertOriginsKept(t, ctx, pool, before)
	if _, err := pool.Exec(ctx, `INSERT INTO issue (id, origin_type) VALUES ('00000000-0000-4000-8000-000000000081', 'sharecrm_chat')`); err != nil {
		t.Fatalf("sharecrm_chat insert after inbox migrations, before 711: %v", err)
	}
	tail := runOptions{
		Direction: "up",
		Files: realMigrationFiles(t, []string{
			"900001_issue_origin_sharecrm_chat",
			"900002_issue_origin_sharecrm_chat_validate",
		}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
	}
	if err := runMigrations(ctx, pool, tail); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, tail); err != nil {
		t.Fatalf("second tail: %v", err)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("711 rebuilt an origin check that already allowed sharecrm_chat: oid %d -> %d", originOID, got)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertIndexValid(t, ctx, pool, "idx_inbox_active_shown")
	for _, version := range []string{
		"695_issue_origin_sharecrm_chat",
		"696_issue_origin_sharecrm_chat_validate",
		"695_inbox_item_returned_at",
		"696_inbox_item_active_shown_idx",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
		"685_docs",
		"694_doc_version_workspace_idx",
	} {
		assertLedger(t, ctx, pool, version, true)
	}
}

// TestPureUpstreamValidatedOriginGainsDocsAndShareCRM starts from upstream's
// already-validated weixin-only 667/668. Those filenames stay recorded, so
// the fork's repaired 667 does not run again. Docs 685-694 create the new
// tables, inbox 695/696 add returned_at, and 732 widens the check. An
// existing rate-limit table keeps its OID and row.
func TestPureUpstreamValidatedOriginGainsDocsAndShareCRM(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareWeixinOnlyIssue(t, ctx, pool)
	if _, err := pool.Exec(ctx, `
		CREATE TABLE runtime_rate_limit (
			runtime_id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			snapshot JSONB NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		INSERT INTO runtime_rate_limit (runtime_id, workspace_id, snapshot, observed_at)
		VALUES ('00000000-0000-4000-8000-000000000071', '00000000-0000-4000-8000-000000000072', '{"kept":true}', now());
		CREATE TABLE inbox_item (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			recipient_type TEXT NOT NULL,
			recipient_id UUID NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			archived BOOLEAN NOT NULL DEFAULT false
		);
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, []string{
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"673_runtime_rate_limit",
	})
	var originalRateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&originalRateOID); err != nil {
		t.Fatal(err)
	}
	before := snapshotOrigins(t, ctx, pool)
	originOID := originConstraintOID(t, ctx, pool)
	options := runOptions{
		Direction: "up",
		Files: realMigrationFiles(t, []string{
			"685_docs",
			"686_doc_folder_pkey_index",
			"687_doc_folder_pkey",
			"688_doc_pkey_index",
			"689_doc_pkey",
			"690_doc_version_pkey_index",
			"691_doc_version_pkey",
			"692_doc_folder_workspace_idx",
			"693_doc_workspace_idx",
			"694_doc_version_workspace_idx",
			"695_inbox_item_returned_at",
			"696_inbox_item_active_shown_idx",
			"900001_issue_origin_sharecrm_chat",
			"900002_issue_origin_sharecrm_chat_validate",
		}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	var currentRateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&currentRateOID); err != nil {
		t.Fatal(err)
	}
	if currentRateOID != originalRateOID {
		t.Fatal("upgrade rebuilt runtime_rate_limit on a pure-upstream database")
	}
	if got := originConstraintOID(t, ctx, pool); got == originOID {
		t.Fatal("743 left the weixin-only origin check in place")
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertRelation(t, ctx, pool, "doc")
	assertIndexValid(t, ctx, pool, "doc_folder_pkey")
	assertLedger(t, ctx, pool, "667_issue_origin_weixin_chat", true)
	assertLedger(t, ctx, pool, "685_docs", true)
	assertLedger(t, ctx, pool, "695_inbox_item_returned_at", true)
	assertLedger(t, ctx, pool, "696_inbox_item_active_shown_idx", true)
	assertLedger(t, ctx, pool, "900001_issue_origin_sharecrm_chat", true)
	assertLedger(t, ctx, pool, "900002_issue_origin_sharecrm_chat_validate", true)
	assertIndexValid(t, ctx, pool, "idx_inbox_active_shown")
	assertLedger(t, ctx, pool, "685_issue_origin_sharecrm_chat", false)
	assertLedger(t, ctx, pool, "686_issue_origin_sharecrm_chat_validate", false)
}

// TestShareCRM697698UpgradesThroughAutopilot is the previous fork tip.
// ShareCRM origin filenames 697/698 are already recorded and the origin
// check is validated. Upstream now uses 697/698 for autopilot_run's
// idempotency key and its unique index, 699-702 for the guest role and
// member_search_access, and the ShareCRM widen continues as 900001/900002.
// The new tail must not swap a check that already allows sharecrm_chat,
// and the retired ledger keys stay beside the new filenames.
func TestShareCRM697698UpgradesThroughAutopilot(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			));
		CREATE TABLE autopilot_run (
			id UUID PRIMARY KEY,
			autopilot_id UUID NOT NULL
		);
		CREATE TABLE member (
			id UUID PRIMARY KEY,
			role TEXT NOT NULL
		);
		ALTER TABLE member ADD CONSTRAINT member_role_check
			CHECK (role IN ('owner', 'admin', 'member'));
		CREATE TABLE workspace_invitation (
			id UUID PRIMARY KEY,
			role TEXT NOT NULL
		);
		ALTER TABLE workspace_invitation ADD CONSTRAINT workspace_invitation_role_check
			CHECK (role IN ('admin', 'member'));
		INSERT INTO member (id, role) VALUES ('00000000-0000-4000-8000-000000000091', 'member');
		INSERT INTO autopilot_run (id, autopilot_id) VALUES ('00000000-0000-4000-8000-000000000092', '00000000-0000-4000-8000-000000000093');
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, append(append([]string{}, historicalShareCRMOriginVersions...),
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"695_inbox_item_returned_at",
		"696_inbox_item_active_shown_idx",
	))
	before := snapshotOrigins(t, ctx, pool)
	originOID := originConstraintOID(t, ctx, pool)
	options := runOptions{
		Direction: "up",
		Files: realMigrationFiles(t, []string{
			"697_autopilot_run_idempotency_key",
			"698_autopilot_run_idempotency_key_idx",
			"699_member_guest_role",
			"700_member_search_access",
			"701_member_search_access_pkey_index",
			"702_member_search_access_pkey",
			"900001_issue_origin_sharecrm_chat",
			"900002_issue_origin_sharecrm_chat_validate",
		}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("second up: %v", err)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("upgrade rebuilt an origin check that already allowed sharecrm_chat: oid %d -> %d", originOID, got)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertRelation(t, ctx, pool, "member_search_access")
	assertIndexValid(t, ctx, pool, "uq_autopilot_run_idempotency_key")
	assertIndexValid(t, ctx, pool, "member_search_access_pkey")
	var idempotency bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'autopilot_run'
			  AND column_name = 'idempotency_key'
		)
	`).Scan(&idempotency); err != nil || !idempotency {
		t.Fatalf("autopilot_run.idempotency_key present = %t, error = %v", idempotency, err)
	}
	var guestAllowed bool
	if err := pool.QueryRow(ctx, `
		SELECT position('guest' IN pg_get_constraintdef(oid)) > 0
		FROM pg_constraint
		WHERE conrelid = 'member'::regclass AND conname = 'member_role_check'
	`).Scan(&guestAllowed); err != nil || !guestAllowed {
		t.Fatalf("member role allows guest = %t, error = %v", guestAllowed, err)
	}
	for _, version := range []string{
		"697_issue_origin_sharecrm_chat",
		"698_issue_origin_sharecrm_chat_validate",
		"697_autopilot_run_idempotency_key",
		"698_autopilot_run_idempotency_key_idx",
		"699_member_guest_role",
		"700_member_search_access",
		"701_member_search_access_pkey_index",
		"702_member_search_access_pkey",
		"703_issue_origin_sharecrm_chat",
		"704_issue_origin_sharecrm_chat_validate",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	} {
		assertLedger(t, ctx, pool, version, true)
	}
}

// TestShareCRM703704UpgradesThroughDocComments is this morning's fork tip.
// ShareCRM origin filenames 703/704 are already recorded and the origin
// check is validated. Upstream now uses 703-707 for doc_comment, 708/709
// for the attachment workspace size index, and 710 for
// autopilot_quota_period.rejection_notified_limit. The ShareCRM widen
// continues as 900001/900002 and must not swap a check that already allows
// sharecrm_chat. The retired ledger keys stay beside the new filenames.
// An existing runtime_rate_limit keeps its OID and row.
func TestShareCRM703704UpgradesThroughDocComments(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			));
		CREATE TABLE runtime_rate_limit (
			runtime_id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			snapshot JSONB NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		INSERT INTO runtime_rate_limit (runtime_id, workspace_id, snapshot, observed_at)
		VALUES ('00000000-0000-4000-8000-0000000000a1', '00000000-0000-4000-8000-0000000000a2', '{"kept":true}', now());
		CREATE TABLE attachment (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			size_bytes BIGINT NOT NULL
		);
		CREATE INDEX idx_attachment_workspace ON attachment (workspace_id);
		CREATE TABLE autopilot_quota_period (
			workspace_id UUID NOT NULL,
			period_start TIMESTAMPTZ NOT NULL,
			period_end TIMESTAMPTZ NOT NULL
		);
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, append(append([]string{}, historicalShareCRMOriginVersions...),
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"673_runtime_rate_limit",
		"697_autopilot_run_idempotency_key",
		"698_autopilot_run_idempotency_key_idx",
		"699_member_guest_role",
		"700_member_search_access",
		"701_member_search_access_pkey_index",
		"702_member_search_access_pkey",
	))
	var originalRateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&originalRateOID); err != nil {
		t.Fatal(err)
	}
	before := snapshotOrigins(t, ctx, pool)
	originOID := originConstraintOID(t, ctx, pool)
	options := runOptions{
		Direction: "up",
		Files: realMigrationFiles(t, []string{
			"703_doc_comment",
			"704_doc_comment_pkey_index",
			"705_doc_comment_pkey",
			"706_doc_comment_doc_idx",
			"707_doc_comment_workspace_idx",
			"708_attachment_workspace_size_idx",
			"709_drop_attachment_workspace_index",
			"710_autopilot_quota_limit_notice",
			"900001_issue_origin_sharecrm_chat",
			"900002_issue_origin_sharecrm_chat_validate",
		}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("second up: %v", err)
	}
	var currentRateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&currentRateOID); err != nil {
		t.Fatal(err)
	}
	if currentRateOID != originalRateOID {
		t.Fatal("upgrade rebuilt runtime_rate_limit on a database already at ShareCRM 703/704")
	}
	var snapshots int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM runtime_rate_limit WHERE snapshot->>'kept' = 'true'`).Scan(&snapshots); err != nil || snapshots != 1 {
		t.Fatalf("kept snapshots = %d, error = %v", snapshots, err)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("upgrade rebuilt an origin check that already allowed sharecrm_chat: oid %d -> %d", originOID, got)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertRelation(t, ctx, pool, "doc_comment")
	assertIndexValid(t, ctx, pool, "doc_comment_pkey")
	assertIndexValid(t, ctx, pool, "doc_comment_doc_idx")
	assertIndexValid(t, ctx, pool, "doc_comment_workspace_idx")
	assertIndexValid(t, ctx, pool, "idx_attachment_workspace_size")
	assertIndexAbsent(t, ctx, pool, "idx_attachment_workspace")
	var hasNotifiedLimit bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'autopilot_quota_period'
			  AND column_name = 'rejection_notified_limit'
		)
	`).Scan(&hasNotifiedLimit); err != nil || !hasNotifiedLimit {
		t.Fatalf("autopilot_quota_period.rejection_notified_limit present = %t, error = %v", hasNotifiedLimit, err)
	}
	for _, version := range []string{
		"703_issue_origin_sharecrm_chat",
		"704_issue_origin_sharecrm_chat_validate",
		"703_doc_comment",
		"704_doc_comment_pkey_index",
		"705_doc_comment_pkey",
		"706_doc_comment_doc_idx",
		"707_doc_comment_workspace_idx",
		"708_attachment_workspace_size_idx",
		"709_drop_attachment_workspace_index",
		"710_autopilot_quota_limit_notice",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
		"673_runtime_rate_limit",
	} {
		assertLedger(t, ctx, pool, version, true)
	}
}

// TestShareCRM711712UpgradesThroughDashboardRange is an older fork tip.
// ShareCRM origin filenames 711/712 are already recorded and the origin
// check is validated. Upstream now uses 711/712 for dashboard_range_view and
// uq_dashboard_range_view_scope. The ShareCRM widen continues as 900001/900002 and
// must not swap a check that already allows sharecrm_chat. The retired
// ledger keys stay beside the new filenames.
func TestShareCRM711712UpgradesThroughDashboardRange(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	prepareShareCRMIssue(t, ctx, pool, true)
	if _, err := pool.Exec(ctx, `
		ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			));
	`); err != nil {
		t.Fatal(err)
	}
	insertLedger(t, ctx, pool, append([]string{}, historicalShareCRMOriginVersions...))
	before := snapshotOrigins(t, ctx, pool)
	originOID := originConstraintOID(t, ctx, pool)
	options := runOptions{
		Direction: "up",
		Files: realMigrationFiles(t, []string{
			"711_dashboard_range_view",
			"712_dashboard_range_view_scope_idx",
			"900001_issue_origin_sharecrm_chat",
			"900002_issue_origin_sharecrm_chat_validate",
		}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("second up: %v", err)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("upgrade rebuilt an origin check that already allowed sharecrm_chat: oid %d -> %d", originOID, got)
	}
	assertOriginsKept(t, ctx, pool, before)
	assertNewChannelWrites(t, ctx, pool)
	assertRelation(t, ctx, pool, "dashboard_range_view")
	assertIndexValid(t, ctx, pool, "uq_dashboard_range_view_scope")
	for _, version := range []string{
		"711_issue_origin_sharecrm_chat",
		"712_issue_origin_sharecrm_chat_validate",
		"711_dashboard_range_view",
		"712_dashboard_range_view_scope_idx",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	} {
		assertLedger(t, ctx, pool, version, true)
	}
}

// TestPreviousShareCRMTipUpgradesThroughCommentIdempotency is the post-#49
// working tip: every migration through 731, plus the retired ShareCRM ledger
// keys 732_issue_origin_sharecrm_chat and
// 733_issue_origin_sharecrm_chat_validate. Upstream reused 732-734 for
// comment idempotency receipts and 735-742 for task_usage_hourly squad
// attribution. Those files must run, and so must upstream 743-755. The new
// ShareCRM filenames 900001/900002 must record themselves without swapping the
// origin check, and a second upgrade must leave the ledger and the OID
// alone. The 735/736, 743/744, 754/755, and 756/757 ShareCRM filenames are
// not on this database.
func TestPreviousShareCRMTipUpgradesThroughCommentIdempotency(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_732",
		skip: append([]string{
			"732_comment_idempotency_receipt",
			"733_comment_idempotency_receipt_key",
			"734_comment_idempotency_receipt_created",
			"735_task_usage_hourly_squad_col",
			"736_task_usage_hourly_squad_uq_idx",
			"737_task_usage_hourly_dirty_squad_uq_idx",
			"738_task_usage_hourly_workspace_squad_idx",
			"739_task_usage_hourly_squad_pipeline",
			"740_task_usage_hourly_drop_legacy_key",
			"741_task_usage_hourly_dirty_drop_legacy_key",
			"742_task_usage_hourly_squad_rollback_merge",
		}, migrationsAfter742...),
		recorded: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM735736UpgradesThroughSquadUsage is the unmerged PR #50
// tip: comment idempotency 732-734 is already applied, and the ShareCRM
// origin pair is recorded as 735_issue_origin_sharecrm_chat /
// 736_issue_origin_sharecrm_chat_validate. Upstream then reused 735-742 for
// squad usage. Those files must still run, and so must upstream 743-755.
// 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 735/736 keys stay in the ledger. The
// 743/744, 754/755, and 756/757 ShareCRM filenames are not on this database.
func TestRecordedShareCRM735736UpgradesThroughSquadUsage(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_735",
		skip: append([]string{
			"735_task_usage_hourly_squad_col",
			"736_task_usage_hourly_squad_uq_idx",
			"737_task_usage_hourly_dirty_squad_uq_idx",
			"738_task_usage_hourly_workspace_squad_idx",
			"739_task_usage_hourly_squad_pipeline",
			"740_task_usage_hourly_drop_legacy_key",
			"741_task_usage_hourly_dirty_drop_legacy_key",
			"742_task_usage_hourly_squad_rollback_merge",
		}, migrationsAfter742...),
		recorded: []string{
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM732And735UpgradesThroughSquadUsage is a database that
// recorded both retired ShareCRM pairs: 732/733 from the post-#49 tip and
// 735/736 from the unmerged PR #50 tip, including comment idempotency
// 732-734. Squad usage 735-742 and upstream 743-755 still apply under their
// own filenames, and 900001/900002 does not rebuild the origin check. The 743/744,
// 754/755, and 756/757 ShareCRM filenames are not on this database.
func TestRecordedShareCRM732And735UpgradesThroughSquadUsage(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_732_735",
		skip: append([]string{
			"735_task_usage_hourly_squad_col",
			"736_task_usage_hourly_squad_uq_idx",
			"737_task_usage_hourly_dirty_squad_uq_idx",
			"738_task_usage_hourly_workspace_squad_idx",
			"739_task_usage_hourly_squad_pipeline",
			"740_task_usage_hourly_drop_legacy_key",
			"741_task_usage_hourly_dirty_drop_legacy_key",
			"742_task_usage_hourly_squad_rollback_merge",
		}, migrationsAfter742...),
		recorded: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM743744UpgradesThroughBlockers is the previous PR #50
// tip: upstream through 742 is applied, and the ShareCRM origin pair is
// recorded as 743_issue_origin_sharecrm_chat /
// 744_issue_origin_sharecrm_chat_validate. Upstream then reused 743-755.
// Those files must still run. 900001/900002 must be a no-op for an origin check
// that already allows sharecrm_chat, and the retired 743/744 keys stay.
// The 754/755 and 756/757 ShareCRM filenames are not on this database.
func TestRecordedShareCRM743744UpgradesThroughBlockers(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_743",
		skip:     migrationsAfter742,
		recorded: []string{
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM732735743UpgradesThroughBlockers is a database that
// recorded retired ShareCRM pairs 732/733, 735/736, and 743/744. Comment
// idempotency, squad usage, and upstream 743-755 were not applied under
// their own filenames. Each of those files still runs, and 900001/900002 does not
// rebuild the origin check. The 754/755 ShareCRM filenames are not on this
// database.
func TestRecordedShareCRM732735743UpgradesThroughBlockers(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_732_735_743",
		skip: append([]string{
			"732_comment_idempotency_receipt",
			"733_comment_idempotency_receipt_key",
			"734_comment_idempotency_receipt_created",
			"735_task_usage_hourly_squad_col",
			"736_task_usage_hourly_squad_uq_idx",
			"737_task_usage_hourly_dirty_squad_uq_idx",
			"738_task_usage_hourly_workspace_squad_idx",
			"739_task_usage_hourly_squad_pipeline",
			"740_task_usage_hourly_drop_legacy_key",
			"741_task_usage_hourly_dirty_drop_legacy_key",
			"742_task_usage_hourly_squad_rollback_merge",
		}, migrationsAfter742...),
		recorded: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM754755UpgradesThroughStageBlockers is the previous
// merged tip (PR #50): upstream through 753 is applied, and the ShareCRM
// origin pair is recorded as 754_issue_origin_sharecrm_chat /
// 755_issue_origin_sharecrm_chat_validate. Upstream then reused 754/755 for
// the top-level blocker skip and the hourly usage rollup. Those files must
// still run, and so does 756_task_transcript_purge. 900001/900002 must be a no-op
// for an origin check that already allows sharecrm_chat, and the retired
// 754/755 keys stay. The retired 756/757 ShareCRM filenames are not on this
// database.
func TestRecordedShareCRM754755UpgradesThroughStageBlockers(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_754",
		skip:     migrationsAfter753,
		recorded: []string{
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM732735743754UpgradesThroughStageBlockers is a database
// that recorded every retired ShareCRM pair from this fork, including
// 756/757. Comment idempotency, squad usage, upstream 743-756 (including
// 756_task_transcript_purge), and the new ShareCRM filenames 900001/900002 still
// run, and 900001/900002 does not rebuild the origin check.
func TestRecordedShareCRM732735743754UpgradesThroughStageBlockers(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_732_735_743_754",
		skip: append([]string{
			"732_comment_idempotency_receipt",
			"733_comment_idempotency_receipt_key",
			"734_comment_idempotency_receipt_created",
			"735_task_usage_hourly_squad_col",
			"736_task_usage_hourly_squad_uq_idx",
			"737_task_usage_hourly_dirty_squad_uq_idx",
			"738_task_usage_hourly_workspace_squad_idx",
			"739_task_usage_hourly_squad_pipeline",
			"740_task_usage_hourly_drop_legacy_key",
			"741_task_usage_hourly_dirty_drop_legacy_key",
			"742_task_usage_hourly_squad_rollback_merge",
		}, migrationsAfter742...),
		recorded: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM756757UpgradesThroughTranscriptPurge is the previous
// merged tip (PR #52): upstream through 755 is applied, and the ShareCRM
// origin pair is recorded as 756_issue_origin_sharecrm_chat /
// 757_issue_origin_sharecrm_chat_validate. Upstream then reused 756 for
// agent_task_queue transcript purge columns. That file must still run.
// 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 756/757 keys stay.
func TestRecordedShareCRM756757UpgradesThroughTranscriptPurge(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_756",
		skip:     migrationsAfter755,
		recorded: []string{
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM757758UpgradesThroughAuthHardening is the previous
// merged tip (PR #54): upstream through 756 is applied, and the ShareCRM
// origin pair is recorded as 757_issue_origin_sharecrm_chat /
// 758_issue_origin_sharecrm_chat_validate. Upstream then reused 757-761 for
// verification lockout, sealed agent secrets, the data-encryption key, and
// tool-detail visibility. Those files must still run. 900001/900002 must be a
// no-op for an origin check that already allows sharecrm_chat, and the
// retired 757/758 keys stay.
func TestRecordedShareCRM757758UpgradesThroughAuthHardening(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_757",
		skip:     migrationsAfter756,
		recorded: []string{
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM762763UpgradesThroughStageCoversManual is the PR #59
// tip: upstream through 761 is applied, and the ShareCRM origin pair is
// recorded as 762_issue_origin_sharecrm_chat /
// 763_issue_origin_sharecrm_chat_validate. Upstream then reused 762 for the
// stage-covered manual blocker view and 763 for workspace_object_purge. Those
// files must still run. 900001/900002 must be a no-op for an origin check that
// already allows sharecrm_chat, and the retired 762/763 keys stay. The
// PR #60 filenames 763_issue_origin_sharecrm_chat /
// 764_issue_origin_sharecrm_chat_validate are not on this database.
func TestRecordedShareCRM762763UpgradesThroughStageCoversManual(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_762",
		skip:     migrationsAfter761,
		recorded: []string{
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM763764UpgradesThroughWorkspaceObjectPurge is the previous
// merged tip (PR #60): upstream through 762 is applied, and the ShareCRM
// origin pair is recorded as 763_issue_origin_sharecrm_chat /
// 764_issue_origin_sharecrm_chat_validate. Upstream then reused 763 for
// workspace_object_purge. That file must still run, and so must upstream
// 764-778 under their account-deletion filenames. 900001/900002 must be a no-op
// for an origin check that already allows sharecrm_chat, and the retired
// 763/764 keys stay.
func TestRecordedShareCRM763764UpgradesThroughWorkspaceObjectPurge(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_763",
		skip:     migrationsAfter762,
		recorded: []string{
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// TestRecordedShareCRM764765UpgradesThroughAccountDeletion is the previous
// merged tip: upstream through 763 is applied, and the ShareCRM origin pair
// is recorded as 764_issue_origin_sharecrm_chat /
// 765_issue_origin_sharecrm_chat_validate. Upstream then reused 764-778 for
// account deletion, its lookup indexes, workspace.deletion_pending_at, and
// agent_task_queue.first_dispatched_at. Those files must still run. 900001/900002
// must be a no-op for an origin check that already allows sharecrm_chat, and
// the retired 764/765 keys stay.
func TestRecordedShareCRM764765UpgradesThroughAccountDeletion(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_764",
		skip:     migrationsAfter763,
		recorded: []string{
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter778 are the files after the previous ShareCRM tip:
// upstream through 778, ShareCRM recorded as 779_issue_origin_sharecrm_chat /
// 780_issue_origin_sharecrm_chat_validate. Upstream reused 779/780 for
// comment.pinned_at and comment_issue_pinned_idx, and 781 validates
// comment_pinned_consistency. 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter778 = []string{
	"779_comment_pinned_at",
	"780_comment_issue_pinned_idx",
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM779780UpgradesThroughPinnedComments is the previous
// merged tip: upstream through 778 is applied, and the ShareCRM origin pair
// is recorded as 779_issue_origin_sharecrm_chat /
// 780_issue_origin_sharecrm_chat_validate. Upstream then reused 779 for
// comment.pinned_at and 780 for comment_issue_pinned_idx. Those files must
// still run. 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 779/780 ShareCRM keys stay. The old files
// are not on disk, so they are not executed again.
func TestRecordedShareCRM779780UpgradesThroughPinnedComments(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_779",
		skip:     migrationsAfter778,
		recorded: []string{
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter780 are the files after this morning's ShareCRM tip:
// upstream through 780 is applied, and the ShareCRM origin pair is recorded
// as 781_issue_origin_sharecrm_chat /
// 782_issue_origin_sharecrm_chat_validate. Upstream then added
// 781_comment_pinned_at_validate, and upstream 782_doc_position adds doc and
// folder order. 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter780 = []string{
	"781_comment_pinned_at_validate",
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM781782UpgradesThroughCommentPinValidate is this
// morning's tip. The base schema is the files in this tree through 780, so
// 779 leaves comment_pinned_consistency NOT VALID. The ShareCRM origin pair
// is already recorded as 781_issue_origin_sharecrm_chat /
// 782_issue_origin_sharecrm_chat_validate, and those orphan ledger keys stay.
// 781_comment_pinned_at_validate then validates the constraint. A database
// that already validated it from this morning's single-file 779 still runs
// that filename; VALIDATE on an already-valid constraint does not rebuild it
// (TestCommentPinValidateIsNoopWhenAlreadyValid). 900001/900002 must be a no-op
// for an origin check that already allows sharecrm_chat. The retired
// ShareCRM files are not on disk, so they are not executed again.
func TestRecordedShareCRM781782UpgradesThroughCommentPinValidate(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_781",
		skip:     migrationsAfter780,
		recorded: []string{
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter781 are the files after the previous ShareCRM tip: upstream
// through 781_comment_pinned_at_validate, ShareCRM recorded as
// 782_issue_origin_sharecrm_chat / 783_issue_origin_sharecrm_chat_validate.
// Upstream then published 782_doc_position. 900001/900002 are the ShareCRM pair
// this release ships.
var migrationsAfter781 = []string{
	"782_doc_position",
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM782783UpgradesThroughDocPosition is the previous
// merged tip. Upstream through 781 is applied, and the ShareCRM origin pair
// is recorded as 782_issue_origin_sharecrm_chat /
// 783_issue_origin_sharecrm_chat_validate. Upstream then reused 782 for
// doc and folder position. Upstream then published 783_project_folder_parent,
// 784_project_folder_parent_name_idx, and
// 785_project_folder_drop_workspace_name_idx. Those files must still run.
// 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 782/783 ShareCRM keys stay. The old files
// are not on disk, so they are not executed again.
func TestRecordedShareCRM782783UpgradesThroughDocPosition(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_782",
		skip:     migrationsAfter781,
		recorded: []string{
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter782 are the files after this morning's ShareCRM tip:
// upstream through 782_doc_position, ShareCRM recorded as
// 783_issue_origin_sharecrm_chat /
// 784_issue_origin_sharecrm_chat_validate. Upstream then published
// 783_project_folder_parent, 784_project_folder_parent_name_idx, and
// 785_project_folder_drop_workspace_name_idx. 900001/900002 are the ShareCRM
// pair this release ships.
var migrationsAfter782 = []string{
	"783_project_folder_parent",
	"784_project_folder_parent_name_idx",
	"785_project_folder_drop_workspace_name_idx",
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM783784UpgradesThroughProjectFolderParent is the
// previous merged tip. Upstream through 782 is applied, and the ShareCRM
// origin pair is recorded as 783_issue_origin_sharecrm_chat /
// 784_issue_origin_sharecrm_chat_validate. Upstream then reused 783 for
// project_folder.parent_id, 784 for uq_project_folder_parent_name, and 785
// to drop uq_project_folder_workspace_name. Those files must still run.
// 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 783/784 ShareCRM keys stay. The old files
// are not on disk, so they are not executed again.
func TestRecordedShareCRM783784UpgradesThroughProjectFolderParent(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_783",
		skip:     migrationsAfter782,
		recorded: []string{
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter785 are the files after the previous ShareCRM tip:
// upstream through 785_project_folder_drop_workspace_name_idx, ShareCRM
// recorded as 786_issue_origin_sharecrm_chat /
// 787_issue_origin_sharecrm_chat_validate. Upstream then published
// 786_issue_notify_cursor, 787_issue_notify_cursor_pending_idx,
// 788_issue_notify_cursor_workspace_idx,
// 789_agent_task_queue_agent_active_index, and
// 790_agent_task_queue_status_statistics. 900001/900002 are the ShareCRM pair
// this release ships.
var migrationsAfter785 = []string{
	"786_issue_notify_cursor",
	"787_issue_notify_cursor_pending_idx",
	"788_issue_notify_cursor_workspace_idx",
	"789_agent_task_queue_agent_active_index",
	"790_agent_task_queue_status_statistics",
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM786787UpgradesThroughNotifyCursor is the previous
// merged tip. Upstream through 785 is applied, and the ShareCRM origin pair
// is recorded as 786_issue_origin_sharecrm_chat /
// 787_issue_origin_sharecrm_chat_validate. Upstream then reused 786-788 for
// issue_notify_cursor and its indexes, and 789/790 for the per-agent active
// task index and status statistics. Those files must still run. 900001/900002
// must be a no-op for an origin check that already allows sharecrm_chat,
// and the retired 786/787 ShareCRM keys stay. The old files are not on
// disk, so they are not executed again.
func TestRecordedShareCRM786787UpgradesThroughNotifyCursor(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_786",
		skip:     migrationsAfter785,
		recorded: []string{
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter790 are the files after the previous ShareCRM tip:
// upstream through 790_agent_task_queue_status_statistics, ShareCRM
// recorded as 791_issue_origin_sharecrm_chat /
// 792_issue_origin_sharecrm_chat_validate. Upstream then published
// 791_doc_visibility, 792_doc_owner_idx, 793_doc_folder_owner_idx, and
// 794_user_git_identity. Upstream then published 795-807 for personal
// access token scopes, MCP OAuth, comment actor source, and MCP call logs.
// 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter790 = []string{
	"791_doc_visibility",
	"792_doc_owner_idx",
	"793_doc_folder_owner_idx",
	"794_user_git_identity",
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM791792UpgradesThroughDocVisibility is the previous
// merged tip. Upstream through 790 is applied, and the ShareCRM origin pair
// is recorded as 791_issue_origin_sharecrm_chat /
// 792_issue_origin_sharecrm_chat_validate. Upstream then reused 791-793 for
// personal docs and their owner indexes, and 794 for user git identity.
// Those files must still run. 900001/900002 must be a no-op for an origin check
// that already allows sharecrm_chat, and the retired 791/792 ShareCRM keys
// stay. The old files are not on disk, so they are not executed again.
func TestRecordedShareCRM791792UpgradesThroughDocVisibility(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_791",
		skip:     migrationsAfter790,
		recorded: []string{
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter794 are the files after the previous ShareCRM tip:
// upstream through 794_user_git_identity, ShareCRM recorded as
// 795_issue_origin_sharecrm_chat /
// 796_issue_origin_sharecrm_chat_validate. Upstream then published
// 795_personal_access_token_scopes through 813_mcp_call_log_user_idx.
// 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter794 = []string{
	"795_personal_access_token_scopes",
	"796_mcp_oauth_tables",
	"797_mcp_oauth_token_hash_idx",
	"798_mcp_oauth_token_grant_idx",
	"799_mcp_oauth_grant_user_idx",
	"800_mcp_oauth_grant_workspace_idx",
	"801_mcp_oauth_token_workspace_idx",
	"802_mcp_oauth_auth_code_expires_idx",
	"803_comment_actor_source",
	"804_mcp_call_log",
	"805_mcp_call_log_ws_user_created_idx",
	"806_mcp_call_log_created_at_idx",
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM795796UpgradesThroughMCP is the previous merged tip.
// Upstream through 794 is applied, and the ShareCRM origin pair is recorded
// as 795_issue_origin_sharecrm_chat /
// 796_issue_origin_sharecrm_chat_validate. Upstream then reused 795-807 for
// personal access token scopes, MCP OAuth, comment actor source, and MCP
// call logs, including idx_mcp_call_log_ws_created. Those files must still
// run. 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 795/796 ShareCRM keys stay. A database
// that recorded the previous sync's 807/808 ShareCRM filenames keeps those
// keys; the files are not on disk, so they are not executed again.
func TestRecordedShareCRM795796UpgradesThroughMCP(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_795",
		skip:     migrationsAfter794,
		recorded: []string{
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter806 are the files after the previous sync tip. Upstream
// through 806_mcp_call_log_created_at_idx is applied, and the ShareCRM
// origin pair is recorded as 807_issue_origin_sharecrm_chat /
// 808_issue_origin_sharecrm_chat_validate. Upstream then published
// 807_mcp_call_log_ws_created_idx and 808_personal_access_token_workspace_idx
// through 813_mcp_call_log_user_idx. 900001/900002 are the ShareCRM pair this
// release ships.
var migrationsAfter806 = []string{
	"807_mcp_call_log_ws_created_idx",
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM807808UpgradesThroughCallLogIndex is the previous
// sync tip on this branch. Upstream through 806 is applied, and the
// ShareCRM origin pair is recorded as 807_issue_origin_sharecrm_chat /
// 808_issue_origin_sharecrm_chat_validate. Upstream then reused 807 for
// idx_mcp_call_log_ws_created and published 808-813 for workspace and
// account cleanup indexes. Those files must still run. 900001/900002 must be a
// no-op for an origin check that already allows sharecrm_chat, and the
// retired 807/808 ShareCRM keys stay. The old files are not on disk, so
// they are not executed again. 808_issue_origin_sharecrm_chat and
// 809_issue_origin_sharecrm_chat_validate were never recorded here.
func TestRecordedShareCRM807808UpgradesThroughCallLogIndex(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_807",
		skip:     migrationsAfter806,
		recorded: []string{
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter807 are the files after the previous sync tip. Upstream
// through 807_mcp_call_log_ws_created_idx is applied, and the ShareCRM
// origin pair is recorded as 808_issue_origin_sharecrm_chat /
// 809_issue_origin_sharecrm_chat_validate. Upstream then published
// 808_personal_access_token_workspace_idx through
// 813_mcp_call_log_user_idx. 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter807 = []string{
	"808_personal_access_token_workspace_idx",
	"809_mcp_oauth_auth_code_workspace_idx",
	"810_mcp_oauth_auth_code_user_idx",
	"811_mcp_oauth_token_user_idx",
	"812_mcp_oauth_grant_user_id_idx",
	"813_mcp_call_log_user_idx",
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM808809UpgradesThroughCleanupIndexes covers the 808/809
// ShareCRM tip. Upstream through 807 is applied, and the ShareCRM origin pair
// is recorded as 808_issue_origin_sharecrm_chat /
// 809_issue_origin_sharecrm_chat_validate. Upstream then reused 808-813 for
// personal access token and MCP cleanup indexes. Those files must still run
// under their published names. 900001/900002 must be a no-op for an origin check
// that already allows sharecrm_chat, and the retired 808/809 ShareCRM keys
// stay. Later ShareCRM filenames, including 814/815, were not recorded on
// this tip. The old files are not on disk, so they are not executed again.
func TestRecordedShareCRM808809UpgradesThroughCleanupIndexes(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_808",
		skip:     migrationsAfter807,
		recorded: []string{
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter813 are the files after the previous ShareCRM tip. Upstream
// through 813_mcp_call_log_user_idx is applied, and the ShareCRM origin pair
// is recorded as 814_issue_origin_sharecrm_chat /
// 815_issue_origin_sharecrm_chat_validate. Upstream then published
// 814_lark_app_connection and 815_lark_app_connection_owner_ws_idx.
// 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter813 = []string{
	"814_lark_app_connection",
	"815_lark_app_connection_owner_ws_idx",
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM814815UpgradesThroughLarkAppConnection covers an earlier
// ShareCRM tip. Upstream through 813 is applied, and the ShareCRM origin pair
// is recorded as 814_issue_origin_sharecrm_chat /
// 815_issue_origin_sharecrm_chat_validate. Upstream then reused 814/815 for
// lark_app_connection and its owner/workspace index. Those files must still
// run under their published names. 900001/900002 must be a no-op for an origin
// check that already allows sharecrm_chat, and the retired 814/815 ShareCRM
// keys stay. The old files are not on disk, so they are not executed again.
func TestRecordedShareCRM814815UpgradesThroughLarkAppConnection(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_814",
		skip:     migrationsAfter813,
		recorded: []string{
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter815 are the files after the previous sync tip. Upstream
// through 815_lark_app_connection_owner_ws_idx is applied, and the ShareCRM
// origin pair is recorded as 816_issue_origin_sharecrm_chat /
// 817_issue_origin_sharecrm_chat_validate. Upstream then published
// 816_channel_chat_session_binding_chat_idx,
// 817_lark_app_connection_workspace_idx, and
// 818_lark_app_connection_auth_version. 900001/900002 are the ShareCRM pair this
// release ships.
var migrationsAfter815 = []string{
	"816_channel_chat_session_binding_chat_idx",
	"817_lark_app_connection_workspace_idx",
	"818_lark_app_connection_auth_version",
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM816817UpgradesThroughChannelBindingIndex is an earlier
// merged tip. Upstream through 815 is applied, and the ShareCRM origin pair
// is recorded as 816_issue_origin_sharecrm_chat /
// 817_issue_origin_sharecrm_chat_validate. Upstream then reused 816 for the
// channel chat binding index, 817 for the Lark workspace index, and 818 for
// lark_app_connection.auth_version. 819_cli_login_code also runs. Those files
// must still run under their published names. 900001/900002 must be a no-op for an
// origin check that already allows sharecrm_chat, and the retired 816/817
// ShareCRM keys stay. The old files are not on disk, so they are not executed
// again.
func TestRecordedShareCRM816817UpgradesThroughChannelBindingIndex(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_816",
		skip:     migrationsAfter815,
		recorded: []string{
			"816_issue_origin_sharecrm_chat",
			"817_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter818 are the files after the previous sync tip. Upstream
// through 818_lark_app_connection_auth_version is applied, and the ShareCRM
// origin pair is recorded as 819_issue_origin_sharecrm_chat /
// 820_issue_origin_sharecrm_chat_validate. Upstream then published
// 819_cli_login_code, then 820-823 (the wakeup conflict index, the
// usage rollup hour range, and the GitHub PR indexes). 900001/900002 are the
// ShareCRM pair this release ships.
var migrationsAfter818 = []string{
	"819_cli_login_code",
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM819820UpgradesThroughCliLoginCode is the previous merged
// tip. Upstream through 818 is applied, and the ShareCRM origin pair is
// recorded as 819_issue_origin_sharecrm_chat /
// 820_issue_origin_sharecrm_chat_validate. Upstream then reused 819 for
// cli_login_code, then 820-823 under their published names. Those files
// must still run. 900001/900002 must be a no-op for an origin check that already
// allows sharecrm_chat, and the retired 819/820 ShareCRM keys stay. The old
// files are not on disk, so they are not executed again.
func TestRecordedShareCRM819820UpgradesThroughCliLoginCode(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_819",
		skip:     migrationsAfter818,
		recorded: []string{
			"819_issue_origin_sharecrm_chat",
			"820_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
			"816_issue_origin_sharecrm_chat",
			"817_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter819 are the files after the previous sync tip. Upstream
// through 819_cli_login_code is applied, and the ShareCRM origin pair is
// recorded as 820_issue_origin_sharecrm_chat /
// 821_issue_origin_sharecrm_chat_validate. Upstream then published
// 820_issue_wakeup_pr_conflicts_index,
// 821_task_usage_hourly_rollup_hour_range, 822_github_pr_open_draft_idx,
// and 823_github_pr_check_run_incomplete_idx. Upstream then published
// 824-832 (the active-agent name index, the drop of
// agent_workspace_name_unique, its rollback index, cli_login_code.consumed_at
// and its lookup indexes, and idx_activity_log_status_changed). 900001/900002 are
// the ShareCRM pair this release ships.
var migrationsAfter819 = []string{
	"820_issue_wakeup_pr_conflicts_index",
	"821_task_usage_hourly_rollup_hour_range",
	"822_github_pr_open_draft_idx",
	"823_github_pr_check_run_incomplete_idx",
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM820821UpgradesThroughWakeupAndUsageIndexes is the
// previous merged tip. Upstream through 819 is applied, and the ShareCRM
// origin pair is recorded as 820_issue_origin_sharecrm_chat /
// 821_issue_origin_sharecrm_chat_validate. Upstream then reused 820 for the
// pull-request conflict wakeup index, 821 for the hourly usage rollup, 822
// for open and draft pull requests, and 823 for incomplete check runs.
// Those files must still run under their published names. 900001/900002 must be a
// no-op for an origin check that already allows sharecrm_chat, and the
// retired 820/821 ShareCRM keys stay. The old files are not on disk, so
// they are not executed again.
func TestRecordedShareCRM820821UpgradesThroughWakeupAndUsageIndexes(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_820",
		skip:     migrationsAfter819,
		recorded: []string{
			"820_issue_origin_sharecrm_chat",
			"821_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
			"816_issue_origin_sharecrm_chat",
			"817_issue_origin_sharecrm_chat_validate",
			"819_issue_origin_sharecrm_chat",
			"820_issue_origin_sharecrm_chat_validate",
			"824_issue_origin_sharecrm_chat",
			"825_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter823 are the files after the previous sync tip. Upstream
// through 823_github_pr_check_run_incomplete_idx is applied, and the
// ShareCRM origin pair is recorded as 824_issue_origin_sharecrm_chat /
// 825_issue_origin_sharecrm_chat_validate. Upstream then published 824-832
// (active-agent name uniqueness, cli_login_code consumption and its indexes,
// and the activity_log status-change index). Upstream then published 833-838
// (issue-delete lookup indexes and the task_usage covering index). 900001/900002
// are the ShareCRM pair this release ships.
var migrationsAfter823 = []string{
	"824_agent_active_name_unique_idx",
	"825_agent_drop_name_unique_constraint",
	"826_agent_name_unique_rollback_idx",
	"827_cli_login_code_consumed_at",
	"828_cli_login_code_challenge_idx",
	"829_cli_login_code_user_idx",
	"830_cli_login_code_unredeemed_expires_idx",
	"831_cli_login_code_consumed_idx",
	"832_activity_log_status_changed_idx",
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM824825UpgradesThroughAgentNameAndLoginIndexes is the
// previous merged tip. Upstream through 823 is applied, and the ShareCRM
// origin pair is recorded as 824_issue_origin_sharecrm_chat /
// 825_issue_origin_sharecrm_chat_validate. Upstream then reused 824 for the
// active-agent name index, 825 to drop agent_workspace_name_unique, 826 for
// that constraint's rollback index, 827-831 for cli_login_code consumption
// and its indexes, and 832 for activity_log status changes. Upstream then
// published 833-838 for the issue-delete lookup indexes and the task_usage
// covering index. Those files must still run under their published names.
// 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 824/825 ShareCRM keys stay. The old files
// are not on disk, so they are not executed again.
func TestRecordedShareCRM824825UpgradesThroughAgentNameAndLoginIndexes(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_824",
		skip:     migrationsAfter823,
		recorded: []string{
			"824_issue_origin_sharecrm_chat",
			"825_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
			"816_issue_origin_sharecrm_chat",
			"817_issue_origin_sharecrm_chat_validate",
			"819_issue_origin_sharecrm_chat",
			"820_issue_origin_sharecrm_chat_validate",
			"820_issue_origin_sharecrm_chat",
			"821_issue_origin_sharecrm_chat_validate",
			"833_issue_origin_sharecrm_chat",
			"834_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter832 are the files after the previous sync tip. Upstream
// through 832_activity_log_status_changed_idx is applied, and the ShareCRM
// origin pair is recorded as 833_issue_origin_sharecrm_chat /
// 834_issue_origin_sharecrm_chat_validate. Upstream then published 833-838
// (issue-delete lookup indexes and the task_usage covering index) and
// 839-842 (comment questions, the unsettled delegated-failure index, skill
// visibility, and per-status agent parking). 900001/900002 are the ShareCRM pair
// this release ships.
var migrationsAfter832 = []string{
	"833_task_supplement_capability_issue_idx",
	"834_task_supplement_issue_idx",
	"835_issue_unread_issue_idx",
	"836_issue_child_event_child_idx",
	"837_issue_child_event_parent_idx",
	"838_task_usage_task_covering_idx",
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM833834UpgradesThroughIssueDeleteIndexes is the previous
// merged tip. Upstream through 832 is applied, and the ShareCRM origin pair
// is recorded as 833_issue_origin_sharecrm_chat /
// 834_issue_origin_sharecrm_chat_validate. Upstream then reused 833 and 834
// for issue-delete lookup indexes and published 835-838 for the remaining
// delete lookups and the task_usage covering index. Upstream then published
// 839-842 for comment questions, the unsettled delegated-failure index,
// skill visibility, and per-status agent parking. Those files must still
// run under their published names. 900001/900002 must be a no-op for an origin
// check that already allows sharecrm_chat, and the retired 833/834 ShareCRM
// keys stay. The retired 839/840 ShareCRM filenames stay absent. The old
// files are not on disk, so they are not executed again.
func TestRecordedShareCRM833834UpgradesThroughIssueDeleteIndexes(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_833",
		skip:     migrationsAfter832,
		recorded: []string{
			"833_issue_origin_sharecrm_chat",
			"834_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
			"816_issue_origin_sharecrm_chat",
			"817_issue_origin_sharecrm_chat_validate",
			"819_issue_origin_sharecrm_chat",
			"820_issue_origin_sharecrm_chat_validate",
			"820_issue_origin_sharecrm_chat",
			"821_issue_origin_sharecrm_chat_validate",
			"824_issue_origin_sharecrm_chat",
			"825_issue_origin_sharecrm_chat_validate",
			"839_issue_origin_sharecrm_chat",
			"840_issue_origin_sharecrm_chat_validate",
			"843_issue_origin_sharecrm_chat",
			"844_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter838 are the files after the previous sync tip. Upstream
// through 838_task_usage_task_covering_idx is applied, and the ShareCRM
// origin pair is recorded as 839_issue_origin_sharecrm_chat /
// 840_issue_origin_sharecrm_chat_validate. Upstream then published
// 839_comment_agent_question, 840_comment_delegated_failure_unsettled_task_idx,
// 841_skill_visibility, and 842_issue_status_parks_agent. 900001/900002 are the
// ShareCRM pair this release ships.
var migrationsAfter838 = []string{
	"839_comment_agent_question",
	"840_comment_delegated_failure_unsettled_task_idx",
	"841_skill_visibility",
	"842_issue_status_parks_agent",
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM839840UpgradesThroughQuestionVisibilityAndParking is the
// previous merged tip. Upstream through 838 is applied, and the ShareCRM
// origin pair is recorded as 839_issue_origin_sharecrm_chat /
// 840_issue_origin_sharecrm_chat_validate. Upstream then reused 839 for
// comment question columns, 840 for the unsettled delegated-failure index,
// 841 for skill visibility, and 842 for per-status agent parking. Those files
// must still run under their published names. 900001/900002 must be a no-op for an
// origin check that already allows sharecrm_chat, and the retired 839/840
// ShareCRM keys stay. The old files are not on disk, so they are not executed
// again.
func TestRecordedShareCRM839840UpgradesThroughQuestionVisibilityAndParking(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_839",
		skip:     migrationsAfter838,
		recorded: []string{
			"839_issue_origin_sharecrm_chat",
			"840_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"732_issue_origin_sharecrm_chat",
			"733_issue_origin_sharecrm_chat_validate",
			"735_issue_origin_sharecrm_chat",
			"736_issue_origin_sharecrm_chat_validate",
			"743_issue_origin_sharecrm_chat",
			"744_issue_origin_sharecrm_chat_validate",
			"754_issue_origin_sharecrm_chat",
			"755_issue_origin_sharecrm_chat_validate",
			"756_issue_origin_sharecrm_chat",
			"757_issue_origin_sharecrm_chat_validate",
			"757_issue_origin_sharecrm_chat",
			"758_issue_origin_sharecrm_chat_validate",
			"762_issue_origin_sharecrm_chat",
			"763_issue_origin_sharecrm_chat_validate",
			"763_issue_origin_sharecrm_chat",
			"764_issue_origin_sharecrm_chat_validate",
			"764_issue_origin_sharecrm_chat",
			"765_issue_origin_sharecrm_chat_validate",
			"779_issue_origin_sharecrm_chat",
			"780_issue_origin_sharecrm_chat_validate",
			"781_issue_origin_sharecrm_chat",
			"782_issue_origin_sharecrm_chat_validate",
			"782_issue_origin_sharecrm_chat",
			"783_issue_origin_sharecrm_chat_validate",
			"783_issue_origin_sharecrm_chat",
			"784_issue_origin_sharecrm_chat_validate",
			"786_issue_origin_sharecrm_chat",
			"787_issue_origin_sharecrm_chat_validate",
			"791_issue_origin_sharecrm_chat",
			"792_issue_origin_sharecrm_chat_validate",
			"795_issue_origin_sharecrm_chat",
			"796_issue_origin_sharecrm_chat_validate",
			"807_issue_origin_sharecrm_chat",
			"808_issue_origin_sharecrm_chat_validate",
			"808_issue_origin_sharecrm_chat",
			"809_issue_origin_sharecrm_chat_validate",
			"814_issue_origin_sharecrm_chat",
			"815_issue_origin_sharecrm_chat_validate",
			"816_issue_origin_sharecrm_chat",
			"817_issue_origin_sharecrm_chat_validate",
			"819_issue_origin_sharecrm_chat",
			"820_issue_origin_sharecrm_chat_validate",
			"820_issue_origin_sharecrm_chat",
			"821_issue_origin_sharecrm_chat_validate",
			"824_issue_origin_sharecrm_chat",
			"825_issue_origin_sharecrm_chat_validate",
			"833_issue_origin_sharecrm_chat",
			"834_issue_origin_sharecrm_chat_validate",
			"843_issue_origin_sharecrm_chat",
			"844_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter842 are the files after the 843/844 ShareCRM tip. Upstream
// through 842_issue_status_parks_agent and 847_autopilot_run_triggered_at_idx
// is applied, and the ShareCRM origin pair is recorded as
// 843_issue_origin_sharecrm_chat /
// 844_issue_origin_sharecrm_chat_validate. Upstream then published 848-857
// (comment delivery obligations and their indexes, the runtime rate-limit
// workspace index, autopilot schedule_changed_at, and nullable parks_agent)
// and 858-950 (secret scanning, unused-index drops, and foreign-key drops).
// 900001/900002 are the ShareCRM pair this release ships.
var migrationsAfter842 = []string{
	"848_comment_delivery_obligation",
	"849_comment_delivery_obligation_unique_idx",
	"850_comment_delivery_obligation_due_idx",
	"851_runtime_rate_limit_workspace_idx",
	"852_autopilot_schedule_changed_at",
	"853_issue_status_parks_agent_nullable",
	"856_comment_delivery_obligation_workspace_issue_idx",
	"857_comment_delivery_obligation_agent_idx",
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM843844UpgradesThroughCommentDelivery is the previous
// merged tip. Upstream through 842 and 847 is applied, and the ShareCRM
// origin pair is recorded as 843_issue_origin_sharecrm_chat /
// 844_issue_origin_sharecrm_chat_validate. Upstream then published 848-857.
// Those files must still run under their published names. 900001/900002 must be a
// no-op for an origin check that already allows sharecrm_chat, and the
// retired 843/844 ShareCRM keys stay. The old files are not on disk, so they
// are not executed again.
func TestRecordedShareCRM843844UpgradesThroughCommentDelivery(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_843",
		skip:     migrationsAfter842,
		recorded: []string{
			"843_issue_origin_sharecrm_chat",
			"844_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"839_issue_origin_sharecrm_chat",
			"840_issue_origin_sharecrm_chat_validate",
			"833_issue_origin_sharecrm_chat",
			"834_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter857 are the files after the previous sync tip. Upstream
// through 857_comment_delivery_obligation_agent_idx is applied, and the
// ShareCRM origin pair is recorded as 858_issue_origin_sharecrm_chat /
// 859_issue_origin_sharecrm_chat_validate. Upstream then published 858-983
// (secret scanning, unused-index drops, foreign-key drops, wakeup indexes,
// project workbench, the remaining small-aggregate foreign keys, and the
// activity indexes). 900001/900002
// are the ShareCRM pair this release ships.
var migrationsAfter857 = []string{
	"858_secret_scan",
	"859_secret_finding_comment_fingerprint_idx",
	"860_secret_finding_workspace_status_idx",
	"861_secret_finding_issue_idx",
	"862_drop_redundant_task_usage_task_id_index",
	"868_attachment_issue_workspace_idx",
	"869_drop_attachment_issue_index",
	"870_drop_issue_title_trgm_index",
	"871_drop_project_title_trgm_index",
	"872_drop_project_description_trgm_index",
	"873_inbox_archived_by_issue_idx",
	"885_drop_redundant_agent_task_queue_issue_id_index",
	"886_drop_redundant_issue_project_index",
	"887_drop_redundant_issue_workspace_index",
	"888_drop_redundant_agent_runtime_workspace_index",
	"889_drop_redundant_github_pr_workspace_index",
	"890_drop_redundant_skill_file_skill_index",
	"891_drop_redundant_agent_skill_agent_index",
	"892_drop_redundant_invocation_target_agent_index",
	"893_drop_redundant_agent_workspace_index",
	"894_drop_redundant_skill_workspace_index",
	"895_drop_redundant_member_workspace_index",
	"896_drop_redundant_squad_member_squad_index",
	"897_drop_task_usage_hourly_workspace_agent_time_index",
	"898_drop_issue_first_executed_at_index",
	"899_drop_autopilot_run_status_index",
	"900_drop_sys_cron_exec_failed_recent_index",
	"901_drop_agent_task_queue_originator_user_id_index",
	"902_drop_agent_task_queue_escalation_for_index",
	"903_drop_agent_task_wakeup_terminal_index",
	"904_feedback_workspace_idx",
	"905_workspace_invitation_workspace_idx",
	"906_drop_autopilot_trigger_foreign_keys",
	"907_task_usage_hourly_rollup_batched",
	"908_drop_activity_log_workspace_foreign_key",
	"909_drop_agent_workspace_foreign_key",
	"910_drop_agent_runtime_workspace_foreign_key",
	"911_drop_attachment_workspace_foreign_key",
	"912_drop_autopilot_workspace_foreign_key",
	"913_drop_chat_session_workspace_foreign_key",
	"914_drop_comment_workspace_foreign_key",
	"915_drop_comment_reaction_workspace_foreign_key",
	"916_drop_daemon_token_workspace_foreign_key",
	"917_drop_feedback_workspace_foreign_key",
	"918_drop_github_installation_workspace_foreign_key",
	"919_drop_github_pull_request_workspace_foreign_key",
	"920_drop_inbox_item_workspace_foreign_key",
	"921_drop_issue_workspace_foreign_key",
	"922_drop_issue_label_workspace_foreign_key",
	"923_drop_issue_reaction_workspace_foreign_key",
	"924_drop_lark_binding_token_workspace_foreign_key",
	"925_drop_lark_installation_workspace_foreign_key",
	"926_drop_member_workspace_foreign_key",
	"927_drop_notification_preference_workspace_foreign_key",
	"928_drop_pinned_item_workspace_foreign_key",
	"929_drop_project_workspace_foreign_key",
	"930_drop_project_resource_workspace_foreign_key",
	"931_drop_skill_workspace_foreign_key",
	"932_drop_squad_workspace_foreign_key",
	"933_drop_task_token_workspace_foreign_key",
	"934_drop_webhook_delivery_workspace_foreign_key",
	"935_drop_workspace_invitation_workspace_foreign_key",
	"936_drop_chat_session_user_foreign_key",
	"937_drop_feedback_user_foreign_key",
	"938_drop_github_installation_user_foreign_key",
	"939_drop_lark_installation_user_foreign_key",
	"940_drop_member_user_foreign_key",
	"941_drop_notification_preference_user_foreign_key",
	"942_drop_personal_access_token_user_foreign_key",
	"943_drop_pinned_item_user_foreign_key",
	"944_drop_skill_user_foreign_key",
	"945_drop_task_token_user_foreign_key",
	"946_drop_workspace_invitation_user_foreign_keys",
	"947_drop_agent_user_foreign_keys",
	"948_drop_agent_runtime_user_foreign_key",
	"949_drop_agent_task_queue_autopilot_run_foreign_key",
	"950_drop_squad_autopilot_run_and_pull_request_foreign_keys",
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM858859UpgradesThroughSecretScanAndForeignKeyDrops is an
// earlier merged tip. Upstream through 857 is applied, and the ShareCRM
// origin pair is recorded as 858_issue_origin_sharecrm_chat /
// 859_issue_origin_sharecrm_chat_validate. Upstream then reused 858 for
// secret scanning and 859 for the secret-finding fingerprint index, and
// published 860-965. Those files must still run under their published names.
// 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 858/859 ShareCRM keys stay. The old files
// are not on disk, so they are not executed again.
func TestRecordedShareCRM858859UpgradesThroughSecretScanAndForeignKeyDrops(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_858",
		skip:     migrationsAfter857,
		recorded: []string{
			"858_issue_origin_sharecrm_chat",
			"859_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"843_issue_origin_sharecrm_chat",
			"844_issue_origin_sharecrm_chat_validate",
			"839_issue_origin_sharecrm_chat",
			"840_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter950 are the files after the previous sync tip. Upstream
// through 950_drop_squad_autopilot_run_and_pull_request_foreign_keys is
// applied, and the ShareCRM origin pair is recorded as
// 951_issue_origin_sharecrm_chat /
// 952_issue_origin_sharecrm_chat_validate. Upstream then reused 951 for
// the wakeup PR-checks index and 952 for issue notify sweep state, and
// published 953-965. Those files must still run under their published names.
// Upstream 966-981 drop the remaining chat, comment, project, skill, and
// member foreign keys. 982 builds the agent completed-activity index and
// 983 builds the project activity feed index. 900001/900002 are the ShareCRM
// pair this release ships.
var migrationsAfter950 = []string{
	"951_issue_wakeup_pr_checks_index",
	"952_issue_notify_sweep_state",
	"953_project_workbench",
	"954_project_chat_session_index",
	"955_project_checkin_due_index",
	"956_task_usage_hourly_rollup_keep_unprocessed_queue",
	"957_task_usage_hourly_dirty_wait_order",
	"958_chat_session_project_main",
	"959_chat_session_agent_state",
	"960_autopilot_chat_turn",
	"961_autopilot_chat_turn_validate",
	"962_github_pr_local_open_workspace_index",
	"963_activity_log_unlinked_workspace_index",
	"964_storage_cleanup_preview",
	"965_project_checkin_quiet_hours",
	"966_drop_agent_task_queue_chat_session_foreign_key",
	"967_drop_attachment_chat_session_foreign_key",
	"968_drop_chat_message_chat_session_foreign_key",
	"969_drop_lark_chat_session_binding_chat_session_foreign_key",
	"970_drop_lark_outbound_card_message_chat_session_foreign_key",
	"971_drop_attachment_chat_message_foreign_key",
	"972_drop_agent_task_queue_trigger_comment_foreign_key",
	"973_drop_attachment_comment_foreign_key",
	"974_drop_comment_parent_foreign_key",
	"975_drop_comment_reaction_comment_foreign_key",
	"976_drop_autopilot_project_foreign_key",
	"977_drop_issue_project_foreign_key",
	"978_drop_project_resource_project_foreign_key",
	"979_drop_agent_skill_skill_foreign_key",
	"980_drop_skill_file_skill_foreign_key",
	"981_drop_lark_user_binding_member_foreign_key",
	"982_agent_task_queue_agent_completed_activity_idx",
	"983_activity_log_project_feed_idx",
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM951952UpgradesThroughWakeupIndexesAndProjectWorkbench is
// the previous merged tip. Upstream through 950 is applied, and the ShareCRM
// origin pair is recorded as 951_issue_origin_sharecrm_chat /
// 952_issue_origin_sharecrm_chat_validate. Upstream then reused 951 for
// idx_issue_wakeup_pr_checks_issue and 952 for issue_notify_sweep_state, and
// published 953-965. Those files must still run under their published names.
// 900001/900002 must be a no-op for an origin check that already allows
// sharecrm_chat, and the retired 951/952 ShareCRM keys stay. The old files
// are not on disk, so they are not executed again.
func TestRecordedShareCRM951952UpgradesThroughWakeupIndexesAndProjectWorkbench(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_951",
		skip:     migrationsAfter950,
		recorded: []string{
			"951_issue_origin_sharecrm_chat",
			"952_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"858_issue_origin_sharecrm_chat",
			"859_issue_origin_sharecrm_chat_validate",
			"843_issue_origin_sharecrm_chat",
			"844_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter983 are the files after the previous sync tip. Upstream
// through 983_activity_log_project_feed_idx is applied, and the ShareCRM
// origin pair is recorded as 984_issue_origin_sharecrm_chat /
// 985_issue_origin_sharecrm_chat_validate. Upstream then reused 984-986
// for Qoder session cleanup and published 987-992. Those files must still
// run under their published names. 900001/900002 are the ShareCRM pair this
// release ships.
var migrationsAfter983 = []string{
	"984_qoder_session_cleanup",
	"985_qoder_session_cleanup_dedupe_idx",
	"986_qoder_session_cleanup_due_idx",
	"987_issue_view_preference_v1_sidebar",
	"988_comment_reply_actions",
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM984985UpgradesThroughQoderCleanupAndReplyActions is
// an earlier merged tip. Upstream through 983 is applied, and the
// ShareCRM origin pair is recorded as 984_issue_origin_sharecrm_chat /
// 985_issue_origin_sharecrm_chat_validate. Upstream then reused 984-986
// for Qoder session cleanup and published 987-992. Those files must still
// run under their published names. 900001/900002 must be a no-op for an origin
// check that already allows sharecrm_chat, and the retired 984/985
// ShareCRM keys stay. The old files are not on disk, so they are not
// executed again.
func TestRecordedShareCRM984985UpgradesThroughQoderCleanupAndReplyActions(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_984",
		skip:     migrationsAfter983,
		recorded: []string{
			"984_issue_origin_sharecrm_chat",
			"985_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"966_issue_origin_sharecrm_chat",
			"967_issue_origin_sharecrm_chat_validate",
			"951_issue_origin_sharecrm_chat",
			"952_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter988 are the files after the previous sync tip. Upstream
// through 988_comment_reply_actions is applied, and the ShareCRM origin
// pair is recorded as 989_issue_origin_sharecrm_chat /
// 990_issue_origin_sharecrm_chat_validate. Upstream then reused 989 for
// idx_qoder_session_cleanup_workspace and 990 for
// idx_agent_task_queue_active_session, and published 991-1045. Those files
// must still run under their published names. 900001/900002 are the ShareCRM
// pair this release ships.
var migrationsAfter988 = []string{
	"989_qoder_session_cleanup_workspace_idx",
	"990_agent_task_queue_active_session_idx",
	"991_chat_session_rolling_summary",
	"992_storage_cleanup_preview_created_at_idx",
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM989990UpgradesThroughQoderIndexesAndChatSummary is
// the previous merged tip. Upstream through 988 is applied, and the
// ShareCRM origin pair is recorded as 989_issue_origin_sharecrm_chat /
// 990_issue_origin_sharecrm_chat_validate. Upstream then reused 989-990
// for Qoder cleanup and active-session indexes and published 991-992.
// Those files must still run under their published names. 900001/900002 must be
// a no-op for an origin check that already allows sharecrm_chat, and the
// retired 989/990 ShareCRM keys stay. The old files are not on disk, so
// they are not executed again.
func TestRecordedShareCRM989990UpgradesThroughQoderIndexesAndChatSummary(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_989",
		skip:     migrationsAfter988,
		recorded: []string{
			"989_issue_origin_sharecrm_chat",
			"990_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"984_issue_origin_sharecrm_chat",
			"985_issue_origin_sharecrm_chat_validate",
			"966_issue_origin_sharecrm_chat",
			"967_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter992 are the files after the previous sync tip. Upstream
// through 992_storage_cleanup_preview_created_at_idx is applied, and the
// ShareCRM origin pair is recorded as 993_issue_origin_sharecrm_chat /
// 994_issue_origin_sharecrm_chat_validate. Upstream then reused 993-994
// for remaining foreign-key drops and published 995-1045. Those files
// must still run under their published names. 900001/900002 are the ShareCRM
// pair this release ships.
var migrationsAfter992 = []string{
	"993_drop_lark_installation_foreign_keys",
	"994_drop_autopilot_run_autopilot_foreign_key",
	"995_drop_autopilot_trigger_autopilot_foreign_key",
	"996_drop_webhook_delivery_autopilot_foreign_key",
	"997_drop_squad_member_squad_foreign_key",
	"998_drop_issue_to_label_label_foreign_key",
	"999_drop_agent_task_queue_parent_task_foreign_key",
	"1000_drop_agent_task_queue_agent_foreign_key",
	"1001_drop_agent_task_queue_issue_foreign_key",
	"1002_drop_agent_task_queue_runtime_foreign_key",
	"1003_drop_autopilot_run_task_foreign_key",
	"1004_drop_lark_outbound_card_message_task_foreign_key",
	"1005_drop_task_message_task_foreign_key",
	"1006_drop_task_token_task_foreign_key",
	"1007_drop_task_usage_task_foreign_key",
	"1008_drop_activity_log_issue_foreign_key",
	"1009_drop_attachment_issue_foreign_key",
	"1010_drop_autopilot_run_issue_foreign_key",
	"1011_drop_comment_issue_foreign_key",
	"1012_drop_inbox_item_issue_foreign_key",
	"1013_drop_issue_parent_issue_foreign_key",
	"1014_drop_issue_dependency_issue_foreign_keys",
	"1015_drop_issue_pull_request_issue_foreign_key",
	"1016_drop_issue_reaction_issue_foreign_key",
	"1017_drop_issue_subscriber_issue_foreign_key",
	"1018_drop_issue_to_label_issue_foreign_key",
	"1019_drop_agent_skill_agent_foreign_key",
	"1020_drop_chat_session_agent_foreign_key",
	"1021_drop_daemon_connection_agent_foreign_key",
	"1022_drop_lark_installation_agent_foreign_key",
	"1023_drop_squad_leader_foreign_key",
	"1024_drop_task_token_agent_foreign_key",
	"1025_drop_agent_runtime_foreign_key",
	"1026_drop_chat_session_runtime_foreign_key",
	"1027_agent_task_queue_runtime_unfinished_idx",
	"1028_issue_pending_report",
	"1029_autopilot_quiet_hours",
	"1030_project_checkin_instructions",
	"1031_project_channel",
	"1032_project_channel_session",
	"1033_chat_session_project_channel",
	"1034_chat_message_quoted_message",
	"1035_chat_draft_restore_quoted_message",
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM993994UpgradesThroughForeignKeyDropsAndQuotedMessages is
// the previous merged tip. Upstream through 992 is applied, and the
// ShareCRM origin pair is recorded as 993_issue_origin_sharecrm_chat /
// 994_issue_origin_sharecrm_chat_validate. Upstream then reused 993-994
// for remaining foreign-key drops and published 995-1045. Those files
// must still run under their published names. 900001/900002 must be a no-op
// for an origin check that already allows sharecrm_chat, and the retired
// 993/994 ShareCRM keys stay. The old files are not on disk, so they are
// not executed again.
func TestRecordedShareCRM993994UpgradesThroughForeignKeyDropsAndQuotedMessages(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_993",
		skip:     migrationsAfter992,
		recorded: []string{
			"993_issue_origin_sharecrm_chat",
			"994_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"989_issue_origin_sharecrm_chat",
			"990_issue_origin_sharecrm_chat_validate",
			"984_issue_origin_sharecrm_chat",
			"985_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter1035 are the files after the previous sync tip. Upstream
// through 1035_chat_draft_restore_quoted_message is applied, and the
// ShareCRM origin pair is recorded as 1036_issue_origin_sharecrm_chat /
// 1037_issue_origin_sharecrm_chat_validate. Upstream then reused 1036-1037
// for two-step verification and published 1038-1045. Those files
// must still run under their published names. 900001/900002 are the ShareCRM
// pair this release ships.
var migrationsAfter1035 = []string{
	"1036_two_factor_auth",
	"1037_auth_login_challenge_user_idx",
	"1038_auth_login_challenge_expires_idx",
	"1039_verification_code_two_factor_purpose",
	"1040_verification_code_two_factor_purpose_validate",
	"1041_passkeys",
	"1042_user_passkey_user_idx",
	"1043_user_passkey_ceremony_user_idx",
	"1044_user_two_factor_period",
	"1045_wakeup_change_actor",
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM10361037UpgradesThroughTwoFactorAndWakeupActor is
// the previous merged tip. Upstream through 1035 is applied, and the
// ShareCRM origin pair is recorded as 1036_issue_origin_sharecrm_chat /
// 1037_issue_origin_sharecrm_chat_validate. Upstream then reused 1036-1037
// for two-step verification and published 1038-1045. Those files
// must still run under their published names. 900001/900002 must be a no-op
// for an origin check that already allows sharecrm_chat, and the retired
// 1036/1037 ShareCRM keys stay. The old files are not on disk, so they are
// not executed again.
func TestRecordedShareCRM10361037UpgradesThroughTwoFactorAndWakeupActor(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_1036",
		skip:     migrationsAfter1035,
		recorded: []string{
			"1036_issue_origin_sharecrm_chat",
			"1037_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"993_issue_origin_sharecrm_chat",
			"994_issue_origin_sharecrm_chat_validate",
			"989_issue_origin_sharecrm_chat",
			"990_issue_origin_sharecrm_chat_validate",
		},
	})
}

// migrationsAfter1045 are upstream 1046-1081 plus the reserved-range ShareCRM
// pair this release ships. Upstream through 1045_wakeup_change_actor is
// applied, and the ShareCRM origin pair is recorded as
// 1046_issue_origin_sharecrm_chat /
// 1047_issue_origin_sharecrm_chat_validate. Those ledger keys stay. The old
// files are not on disk, so they are not executed again. Upstream reused
// 1046-1047 for the unfinished issue-task index and project member chat, then
// published 1048-1081. Those files must still run under their published
// names. 900001/900002 run because the ledger key is the full filename.
var migrationsAfter1045 = []string{
	"1046_agent_task_queue_issue_unfinished_idx",
	"1047_project_member_chat",
	"1048_project_member_chat_checkin_due_idx",
	"1049_sidebar_projects",
	"1050_user_layout_tour",
	"1051_agent_task_queue_claim_rank_idx",
	"1052_drop_agent_task_queue_claim_candidates_index",
	"1053_inbox_item_settlement_times",
	"1054_project_member_chat_workspace_idx",
	"1055_sub_issue_delivery_events",
	"1056_sub_issue_delivery_events_validate",
	"1057_issue_status_changed_at",
	"1058_issue_blocker_skip_unstaged",
	"1059_comment_source_task_id_idx",
	"1060_browser_push",
	"1061_browser_push_user_idx",
	"1062_browser_push_expires_idx",
	"1063_webhook_delivery_failed_dedupe_idx",
	"1064_comment_agent_author_idx",
	"1065_issue_agent_creator_idx",
	"1066_agent_task_queue_agent_issue_idx",
	"1067_entitlement_limit_overage_notified_limits",
	"1068_account_suspension",
	"1069_share_link_code_hash",
	"1070_share_link_code_hash_uidx",
	"1071_storage_cleanup_preview_unused",
	"1072_app_action_request_workspace_idx",
	"1073_member_join_source",
	"1074_workspace_invitation_revoked_status",
	"1075_user_acquisition",
	"1076_user_acquisition_channel_created_at_idx",
	"1077_two_factor_run_protection",
	"1078_two_factor_grant_user_idx",
	"1079_verification_code_send",
	"1080_channel_binding_token_user_name",
	"1081_verification_code_send_window_started_at_idx",
	"1082_agent_instruction_change",
	"1083_task_usage_hourly_recompute_dirty_agents",
	"1084_issue_normalized_title_idx",
	"1085_github_pull_request_local_reporter",
	"1086_task_usage_hourly_agent_lookup",
	"900001_issue_origin_sharecrm_chat",
	"900002_issue_origin_sharecrm_chat_validate",
}

// TestRecordedShareCRM10461047UpgradesToReservedRange is the previous merged
// tip. Upstream through 1045 is applied, and the ShareCRM origin pair is
// recorded as 1046_issue_origin_sharecrm_chat /
// 1047_issue_origin_sharecrm_chat_validate. 900001/900002 must be a no-op
// for an origin check that already allows sharecrm_chat, and the retired
// 1046/1047 ShareCRM keys stay. The old files are not on disk, so they are
// not executed again.
func TestRecordedShareCRM10461047UpgradesToReservedRange(t *testing.T) {
	upgradeFromRecordedShareCRMKeys(t, recordedShareCRMUpgrade{
		database: "origin_prev_1046",
		skip:     migrationsAfter1045,
		recorded: []string{
			"1046_issue_origin_sharecrm_chat",
			"1047_issue_origin_sharecrm_chat_validate",
		},
		absentAfter: []string{
			"1036_issue_origin_sharecrm_chat",
			"1037_issue_origin_sharecrm_chat_validate",
			"993_issue_origin_sharecrm_chat",
			"994_issue_origin_sharecrm_chat_validate",
		},
	})
}

type recordedShareCRMUpgrade struct {
	database    string
	skip        []string
	recorded    []string
	absentAfter []string
}

func upgradeFromRecordedShareCRMKeys(t *testing.T, spec recordedShareCRMUpgrade) {
	t.Helper()
	if testing.Short() {
		t.Skip("postgres upgrade regression")
	}
	admin := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	name := fmt.Sprintf("%s_%d", spec.database, time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer dropCancel()
		_, _ = admin.Exec(dropCtx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name)
		_, _ = admin.Exec(dropCtx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize())
	})

	pool := openPoolURL(t, databaseURLFor(t, name))
	files, err := migrations.Files("up")
	if err != nil {
		t.Fatal(err)
	}
	skip := map[string]bool{}
	for _, version := range spec.skip {
		skip[version] = true
	}
	base := make([]string, 0, len(files))
	for _, file := range files {
		if skip[migrations.ExtractVersion(file)] {
			continue
		}
		base = append(base, file)
	}
	baseOptions := runOptions{
		Direction:             "up",
		Files:                 base,
		SchemaMigrationsTable: "schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
		Conditions:            conditionsForDirection("up"),
	}
	if err := runMigrations(ctx, pool, baseOptions); err != nil {
		t.Fatalf("previous tip schema: %v", err)
	}
	insertLedger(t, ctx, pool, spec.recorded)
	insertChannelIssue(t, ctx, pool, "sharecrm_chat")
	insertChannelIssue(t, ctx, pool, "weixin_chat")
	insertChannelIssue(t, ctx, pool, "slack_chat")
	if _, err := pool.Exec(ctx, `
		INSERT INTO channel_installation (
			workspace_id, agent_id, channel_type, config, installer_user_id
		) VALUES
			('00000000-0000-4000-8000-0000000000a1', '00000000-0000-4000-8000-0000000000a2', 'sharecrm', '{"app_id":"sharecrm-kept","app_secret_encrypted":"sealed"}', '00000000-0000-4000-8000-0000000000a3'),
			('00000000-0000-4000-8000-0000000000a1', '00000000-0000-4000-8000-0000000000a4', 'slack', '{"app_id":"slack-kept"}', '00000000-0000-4000-8000-0000000000a3'),
			('00000000-0000-4000-8000-0000000000a1', '00000000-0000-4000-8000-0000000000a5', 'weixin', '{"app_id":"weixin-kept"}', '00000000-0000-4000-8000-0000000000a3')
	`); err != nil {
		t.Fatalf("insert channel installations: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO runtime_rate_limit (runtime_id, workspace_id, snapshot, observed_at)
		VALUES ('00000000-0000-4000-8000-0000000000b1', '00000000-0000-4000-8000-0000000000a1', '{"kept":true}', now())
	`); err != nil {
		t.Fatalf("insert rate-limit snapshot: %v", err)
	}
	originOID := originConstraintOID(t, ctx, pool)
	var rateOID uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&rateOID); err != nil {
		t.Fatal(err)
	}
	var sharecrmBefore, installsBefore, snapshotsBefore int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE origin_type = 'sharecrm_chat'`).Scan(&sharecrmBefore); err != nil || sharecrmBefore != 1 {
		t.Fatalf("sharecrm issues before upgrade = %d, error = %v", sharecrmBefore, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM channel_installation WHERE config->>'app_id' IN ('sharecrm-kept', 'slack-kept', 'weixin-kept')`).Scan(&installsBefore); err != nil || installsBefore != 3 {
		t.Fatalf("installations before upgrade = %d, error = %v", installsBefore, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM runtime_rate_limit WHERE snapshot->>'kept' = 'true'`).Scan(&snapshotsBefore); err != nil || snapshotsBefore != 1 {
		t.Fatalf("kept rate-limit rows before upgrade = %d, error = %v", snapshotsBefore, err)
	}

	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 files,
		SchemaMigrationsTable: "schema_migrations",
		AdvisoryLockKey:       baseOptions.AdvisoryLockKey,
		Hooks:                 hooksForDirection("up"),
		Conditions:            conditionsForDirection("up"),
	}); err != nil {
		t.Fatalf("upgrade from previous tip: %v", err)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("upgrade rebuilt an origin check that already allowed sharecrm_chat: oid %d -> %d", originOID, got)
	}
	var sharecrmAfter, installsAfter, snapshotsAfter int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE origin_type = 'sharecrm_chat'`).Scan(&sharecrmAfter); err != nil || sharecrmAfter != 1 {
		t.Fatalf("sharecrm issues after upgrade = %d, error = %v", sharecrmAfter, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM channel_installation WHERE config->>'app_id' IN ('sharecrm-kept', 'slack-kept', 'weixin-kept')`).Scan(&installsAfter); err != nil || installsAfter != 3 {
		t.Fatalf("kept installations after upgrade = %d, error = %v", installsAfter, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM runtime_rate_limit WHERE snapshot->>'kept' = 'true'`).Scan(&snapshotsAfter); err != nil || snapshotsAfter != 1 {
		t.Fatalf("kept rate-limit rows after upgrade = %d, error = %v", snapshotsAfter, err)
	}
	assertRelation(t, ctx, pool, "comment_idempotency_receipt")
	assertIndexValid(t, ctx, pool, "uq_comment_idempotency_receipt_key")
	assertIndexValid(t, ctx, pool, "idx_comment_idempotency_receipt_created")
	assertSquadUsageShape(t, ctx, pool)
	assertBlockerAndQuotaShape(t, ctx, pool)
	assertStageBlockerSkipAndUsageRollup(t, ctx, pool)
	assertTranscriptPurgeColumns(t, ctx, pool)
	assertValidatedChannelOrigins(t, ctx, pool)
	assertRelation(t, ctx, pool, "workspace_object_purge")
	assertAccountDeletionShape(t, ctx, pool)
	assertPinnedCommentShape(t, ctx, pool)
	assertDocPositionColumns(t, ctx, pool)
	assertNestedProjectFolders(t, ctx, pool)
	assertNotifyCursorAndActiveTaskIndex(t, ctx, pool)
	assertPersonalDocsAndGitIdentity(t, ctx, pool)
	assertScopedTokensMCPAndCallLog(t, ctx, pool)
	assertRelation(t, ctx, pool, "lark_app_connection")
	assertIndexValid(t, ctx, pool, "uq_lark_app_connection_owner_ws")
	assertIndexValid(t, ctx, pool, "idx_channel_chat_session_binding_chat")
	assertIndexValid(t, ctx, pool, "idx_lark_app_connection_workspace")
	var hasAuthVersion bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'lark_app_connection'
			  AND column_name = 'auth_version'
		)
	`).Scan(&hasAuthVersion); err != nil || !hasAuthVersion {
		t.Fatalf("lark_app_connection.auth_version present = %t, error = %v", hasAuthVersion, err)
	}
	assertRelation(t, ctx, pool, "cli_login_code")
	assertIndexValid(t, ctx, pool, "idx_issue_wakeup_pr_conflicts_issue")
	assertIndexValid(t, ctx, pool, "idx_github_pull_request_open_draft")
	assertIndexValid(t, ctx, pool, "idx_github_pull_request_check_run_incomplete")
	assertIndexValid(t, ctx, pool, "agent_workspace_active_name_unique")
	assertIndexAbsent(t, ctx, pool, "agent_workspace_name_unique")
	var hasConsumedAt bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'cli_login_code'
			  AND column_name = 'consumed_at'
		)
	`).Scan(&hasConsumedAt); err != nil || !hasConsumedAt {
		t.Fatalf("cli_login_code.consumed_at present = %t, error = %v", hasConsumedAt, err)
	}
	assertIndexValid(t, ctx, pool, "idx_cli_login_code_challenge")
	assertIndexValid(t, ctx, pool, "idx_cli_login_code_user")
	assertIndexValid(t, ctx, pool, "idx_cli_login_code_unredeemed_expires")
	assertIndexValid(t, ctx, pool, "idx_cli_login_code_consumed")
	assertIndexValid(t, ctx, pool, "idx_activity_log_status_changed")
	assertIndexValid(t, ctx, pool, "idx_task_supplement_capability_issue")
	assertIndexValid(t, ctx, pool, "idx_task_supplement_issue")
	assertIndexValid(t, ctx, pool, "idx_issue_unread_issue")
	assertIndexValid(t, ctx, pool, "idx_issue_child_event_child")
	assertIndexValid(t, ctx, pool, "idx_issue_child_event_parent")
	assertIndexValid(t, ctx, pool, "idx_task_usage_task_covering")
	assertQuestionSkillAndParkedStatus(t, ctx, pool)
	present := append([]string{}, spec.recorded...)
	present = append(present,
		"732_comment_idempotency_receipt",
		"733_comment_idempotency_receipt_key",
		"734_comment_idempotency_receipt_created",
		"735_task_usage_hourly_squad_col",
		"736_task_usage_hourly_squad_uq_idx",
		"737_task_usage_hourly_dirty_squad_uq_idx",
		"738_task_usage_hourly_workspace_squad_idx",
		"739_task_usage_hourly_squad_pipeline",
		"740_task_usage_hourly_drop_legacy_key",
		"741_task_usage_hourly_dirty_drop_legacy_key",
		"742_task_usage_hourly_squad_rollback_merge",
		"673_runtime_rate_limit",
	)
	present = append(present, migrationsAfter742...)
	for _, version := range present {
		assertLedger(t, ctx, pool, version, true)
	}
	for _, version := range spec.absentAfter {
		assertLedger(t, ctx, pool, version, false)
	}
	var before int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 files,
		SchemaMigrationsTable: "schema_migrations",
		AdvisoryLockKey:       baseOptions.AdvisoryLockKey,
		Hooks:                 hooksForDirection("up"),
		Conditions:            conditionsForDirection("up"),
	}); err != nil {
		t.Fatalf("second upgrade: %v", err)
	}
	var after int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("second upgrade recorded %d versions, had %d", after, before)
	}
	if got := originConstraintOID(t, ctx, pool); got != originOID {
		t.Fatalf("second upgrade rebuilt the origin check: oid %d -> %d", originOID, got)
	}
	var rateAfter uint32
	if err := pool.QueryRow(ctx, `SELECT 'runtime_rate_limit'::regclass::oid`).Scan(&rateAfter); err != nil {
		t.Fatal(err)
	}
	if rateAfter != rateOID {
		t.Fatalf("upgrade rebuilt runtime_rate_limit: oid %d -> %d", rateOID, rateAfter)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM runtime_rate_limit WHERE snapshot->>'kept' = 'true'`).Scan(&snapshotsAfter); err != nil || snapshotsAfter != 1 {
		t.Fatalf("kept rate-limit rows after second upgrade = %d, error = %v", snapshotsAfter, err)
	}
}
func prepareShareCRMIssue(t *testing.T, ctx context.Context, pool *pgxpool.Pool, validated bool) {
	t.Helper()
	validate := ""
	if validated {
		validate = "ALTER TABLE issue VALIDATE CONSTRAINT issue_origin_type_check;"
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE issue (id UUID PRIMARY KEY, origin_type TEXT NULL);
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'sharecrm_chat',
				'custom_origin', 'weird''origin'
			)) NOT VALID;
		`+validate+`
		INSERT INTO issue (id, origin_type) VALUES
			('00000000-0000-4000-8000-000000000011', 'sharecrm_chat'),
			('00000000-0000-4000-8000-000000000012', 'custom_origin'),
			('00000000-0000-4000-8000-000000000013', 'weird''origin')
	`); err != nil {
		t.Fatal(err)
	}
}

func prepareWeixinOnlyIssue(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		CREATE TABLE issue (id UUID PRIMARY KEY, origin_type TEXT NULL);
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN (
				'autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create',
				'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat'
			));
		INSERT INTO issue (id, origin_type) VALUES
			('00000000-0000-4000-8000-000000000014', 'weixin_chat')
	`); err != nil {
		t.Fatal(err)
	}
}

func runOriginMigrations(t *testing.T, ctx context.Context, pool *pgxpool.Pool, schema string) {
	t.Helper()
	versions := []string{
		"667_issue_origin_weixin_chat",
		"668_issue_origin_weixin_chat_validate",
		"900001_issue_origin_sharecrm_chat",
		"900002_issue_origin_sharecrm_chat_validate",
	}
	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
	}); err != nil {
		t.Fatal(err)
	}
}

func snapshotOrigins(t *testing.T, ctx context.Context, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT id::text, origin_type FROM issue`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, origin string
		if err := rows.Scan(&id, &origin); err != nil {
			t.Fatal(err)
		}
		out[id] = origin
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("fixture inserted no issue rows")
	}
	return out
}

func assertOriginsKept(t *testing.T, ctx context.Context, pool *pgxpool.Pool, before map[string]string) {
	t.Helper()
	assertValidatedChannelOrigins(t, ctx, pool)
	for id, origin := range before {
		var got string
		if err := pool.QueryRow(ctx, `SELECT origin_type FROM issue WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatalf("read kept issue %s: %v", id, err)
		}
		if got != origin {
			t.Fatalf("issue %s origin = %q, want %q", id, got, origin)
		}
	}
}

func assertNewChannelWrites(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, origin := range []string{"sharecrm_chat", "weixin_chat", "custom_origin"} {
		if origin == "custom_origin" && !originListContains(t, ctx, pool, origin) {
			continue
		}
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", rand.Uint32())
		if _, err := pool.Exec(ctx, `INSERT INTO issue (id, origin_type) VALUES ($1, $2)`, id, origin); err != nil {
			t.Fatalf("insert %s: %v", origin, err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
	}
}

func assertValidatedChannelOrigins(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	var validated bool
	var definition string
	if err := pool.QueryRow(ctx, `
		SELECT convalidated, pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = to_regclass('issue') AND conname = 'issue_origin_type_check'
	`).Scan(&validated, &definition); err != nil {
		t.Fatal(err)
	}
	if !validated {
		t.Fatalf("origin check not validated: %s", definition)
	}
	for _, origin := range []string{"weixin_chat", "sharecrm_chat"} {
		if !strings.Contains(definition, "'"+origin+"'") {
			t.Fatalf("origin check missing %s: %s", origin, definition)
		}
	}
}

func originListContains(t *testing.T, ctx context.Context, pool *pgxpool.Pool, origin string) bool {
	t.Helper()
	var definition string
	if err := pool.QueryRow(ctx, `
		SELECT pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = to_regclass('issue') AND conname = 'issue_origin_type_check'
	`).Scan(&definition); err != nil {
		t.Fatal(err)
	}
	return strings.Contains(definition, "'"+strings.ReplaceAll(origin, "'", "''")+"'")
}

func originConstraintOID(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uint32 {
	t.Helper()
	var oid uint32
	if err := pool.QueryRow(ctx, `
		SELECT oid FROM pg_constraint
		WHERE conrelid = to_regclass('issue') AND conname = 'issue_origin_type_check'
	`).Scan(&oid); err != nil {
		t.Fatal(err)
	}
	return oid
}

func insertLedger(t *testing.T, ctx context.Context, pool *pgxpool.Pool, versions []string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		t.Fatal(err)
	}
	for _, version := range versions {
		if _, err := pool.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1) ON CONFLICT DO NOTHING`, version); err != nil {
			t.Fatal(err)
		}
	}
}

func assertLedger(t *testing.T, ctx context.Context, pool *pgxpool.Pool, version string, want bool) {
	t.Helper()
	var got bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("ledger %s recorded = %t, want %t", version, got, want)
	}
}

func assertNestedProjectFolders(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	var present bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'project_folder'
			  AND column_name = 'parent_id'
		)
	`).Scan(&present); err != nil || !present {
		t.Fatalf("project_folder.parent_id present = %t, error = %v", present, err)
	}
	assertIndexValid(t, ctx, pool, "uq_project_folder_parent_name")
	assertIndexAbsent(t, ctx, pool, "uq_project_folder_workspace_name")
}

func assertNotifyCursorAndActiveTaskIndex(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	assertRelation(t, ctx, pool, "issue_notify_cursor")
	assertIndexValid(t, ctx, pool, "idx_issue_notify_cursor_pending_since")
	assertIndexValid(t, ctx, pool, "idx_issue_notify_cursor_workspace_id")
	assertIndexValid(t, ctx, pool, "idx_agent_task_queue_agent_active")
	var target int
	if err := pool.QueryRow(ctx, `
		SELECT a.attstattarget
		FROM pg_attribute a
		WHERE a.attrelid = to_regclass('agent_task_queue')
		  AND a.attname = 'status'
	`).Scan(&target); err != nil || target != 1000 {
		t.Fatalf("agent_task_queue.status statistics target = %d, error = %v", target, err)
	}
}

func assertScopedTokensMCPAndCallLog(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, column := range []struct{ table, name string }{
		{"personal_access_token", "scopes"},
		{"personal_access_token", "workspace_id"},
		{"comment", "actor_source"},
		{"comment", "actor_source_label"},
	} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = $1
				  AND column_name = $2
			)
		`, column.table, column.name).Scan(&present); err != nil || !present {
			t.Fatalf("%s.%s present = %t, error = %v", column.table, column.name, present, err)
		}
	}
	for _, relation := range []string{
		"mcp_oauth_client",
		"mcp_oauth_auth_code",
		"mcp_oauth_grant",
		"mcp_oauth_token",
		"mcp_call_log",
	} {
		assertRelation(t, ctx, pool, relation)
	}
	for _, index := range []string{
		"uq_mcp_oauth_token_hash",
		"idx_mcp_oauth_token_grant",
		"idx_mcp_oauth_grant_user",
		"idx_mcp_oauth_grant_workspace",
		"idx_mcp_oauth_token_workspace",
		"idx_mcp_oauth_auth_code_expires",
		"idx_mcp_call_log_ws_user_created",
		"idx_mcp_call_log_created_at",
		"idx_mcp_call_log_ws_created",
		"idx_personal_access_token_workspace",
		"idx_mcp_oauth_auth_code_workspace",
		"idx_mcp_oauth_auth_code_user",
		"idx_mcp_oauth_token_user",
		"idx_mcp_oauth_grant_user_id",
		"idx_mcp_call_log_user",
	} {
		assertIndexValid(t, ctx, pool, index)
	}
}

func assertPersonalDocsAndGitIdentity(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, column := range []struct{ table, name string }{
		{"doc", "visibility"},
		{"doc", "owner_id"},
		{"doc_folder", "visibility"},
		{"doc_folder", "owner_id"},
		{"user", "github_user_id"},
		{"user", "github_login"},
		{"user", "git_name"},
		{"user", "git_email"},
	} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = $1
				  AND column_name = $2
			)
		`, column.table, column.name).Scan(&present); err != nil || !present {
			t.Fatalf("%s.%s present = %t, error = %v", column.table, column.name, present, err)
		}
	}
	assertIndexValid(t, ctx, pool, "doc_owner_private_idx")
	assertIndexValid(t, ctx, pool, "doc_folder_owner_private_idx")
}

func assertDocPositionColumns(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, table := range []string{"doc", "doc_folder"} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = $1
				  AND column_name = 'position'
			)
		`, table).Scan(&present); err != nil || !present {
			t.Fatalf("%s.position present = %t, error = %v", table, present, err)
		}
	}
}

func assertPinnedCommentShape(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, column := range []string{"pinned_at", "pinned_by_type", "pinned_by_id"} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = 'comment'
				  AND column_name = $1
			)
		`, column).Scan(&present); err != nil || !present {
			t.Fatalf("comment.%s present = %t, error = %v", column, present, err)
		}
	}
	assertIndexValid(t, ctx, pool, "comment_issue_pinned_idx")
	assertCommentPinValidated(t, ctx, pool, true)
}

func assertCommentPinValidated(t *testing.T, ctx context.Context, pool *pgxpool.Pool, want bool) {
	t.Helper()
	var validated bool
	if err := pool.QueryRow(ctx, `
		SELECT convalidated
		FROM pg_constraint
		WHERE conrelid = to_regclass('comment')
		  AND conname = 'comment_pinned_consistency'
	`).Scan(&validated); err != nil {
		t.Fatal(err)
	}
	if validated != want {
		t.Fatalf("comment_pinned_consistency validated = %t, want %t", validated, want)
	}
}

func commentPinConstraintOID(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uint32 {
	t.Helper()
	var oid uint32
	if err := pool.QueryRow(ctx, `
		SELECT oid FROM pg_constraint
		WHERE conrelid = to_regclass('comment') AND conname = 'comment_pinned_consistency'
	`).Scan(&oid); err != nil {
		t.Fatal(err)
	}
	return oid
}

func TestCommentPinValidateIsNoopWhenAlreadyValid(t *testing.T) {
	ctx, pool, schema := newOriginSandbox(t)
	if _, err := pool.Exec(ctx, `
		CREATE TABLE comment (id UUID PRIMARY KEY);
		ALTER TABLE comment
			ADD COLUMN pinned_at TIMESTAMPTZ NULL,
			ADD COLUMN pinned_by_type TEXT NULL,
			ADD COLUMN pinned_by_id UUID NULL;
		ALTER TABLE comment
			ADD CONSTRAINT comment_pinned_consistency CHECK (
				(pinned_at IS NULL AND pinned_by_type IS NULL AND pinned_by_id IS NULL)
				OR (pinned_at IS NOT NULL AND pinned_by_type IS NOT NULL AND pinned_by_id IS NOT NULL)
			);
	`); err != nil {
		t.Fatal(err)
	}
	oid := commentPinConstraintOID(t, ctx, pool)
	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{"781_comment_pinned_at_validate"}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
	}); err != nil {
		t.Fatal(err)
	}
	if got := commentPinConstraintOID(t, ctx, pool); got != oid {
		t.Fatalf("validate rebuilt an already-valid pin constraint: oid %d -> %d", oid, got)
	}
	assertCommentPinValidated(t, ctx, pool, true)

	ctx, pool, schema = newOriginSandbox(t)
	if _, err := pool.Exec(ctx, `
		CREATE TABLE comment (id UUID PRIMARY KEY);
		ALTER TABLE comment
			ADD COLUMN pinned_at TIMESTAMPTZ NULL,
			ADD COLUMN pinned_by_type TEXT NULL,
			ADD COLUMN pinned_by_id UUID NULL;
		ALTER TABLE comment
			ADD CONSTRAINT comment_pinned_consistency CHECK (
				(pinned_at IS NULL AND pinned_by_type IS NULL AND pinned_by_id IS NULL)
				OR (pinned_at IS NOT NULL AND pinned_by_type IS NOT NULL AND pinned_by_id IS NOT NULL)
			) NOT VALID;
	`); err != nil {
		t.Fatal(err)
	}
	assertCommentPinValidated(t, ctx, pool, false)
	oid = commentPinConstraintOID(t, ctx, pool)
	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{"781_comment_pinned_at_validate"}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       testLockKey(),
	}); err != nil {
		t.Fatal(err)
	}
	if got := commentPinConstraintOID(t, ctx, pool); got != oid {
		t.Fatalf("validate rebuilt the pin constraint: oid %d -> %d", oid, got)
	}
	assertCommentPinValidated(t, ctx, pool, true)
}

func assertAccountDeletionShape(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	assertRelation(t, ctx, pool, "account_deletion")
	for _, column := range []struct{ table, name string }{
		{"user", "deleted_at"},
		{"verification_code", "purpose"},
		{"workspace", "deletion_pending_at"},
		{"agent_task_queue", "first_dispatched_at"},
	} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = $1
				  AND column_name = $2
			)
		`, column.table, column.name).Scan(&present); err != nil || !present {
			t.Fatalf("%s.%s present = %t, error = %v", column.table, column.name, present, err)
		}
	}
	for _, index := range []string{
		"uq_account_deletion_user",
		"idx_account_deletion_due",
		"idx_agent_task_queue_cancelled_by",
		"idx_task_token_user",
		"idx_daemon_token_owner",
		"idx_cloud_agent_connection_owner",
		"idx_issue_unread_user",
		"idx_pinned_item_user",
		"idx_notification_preference_user",
		"idx_member_search_access_user",
		"idx_plugin_storage_user_scope",
		"idx_chat_pinned_agent_user",
	} {
		assertIndexValid(t, ctx, pool, index)
	}
}

func assertTranscriptPurgeColumns(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, column := range []string{"transcript_purged_at", "transcript_purged_by"} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = 'agent_task_queue'
				  AND column_name = $1
			)
		`, column).Scan(&present); err != nil || !present {
			t.Fatalf("agent_task_queue.%s present = %t, error = %v", column, present, err)
		}
	}
}

func assertStageBlockerSkipAndUsageRollup(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	var blocker, rollup string
	if err := pool.QueryRow(ctx, `SELECT pg_get_functiondef('record_issue_stage_blockers()'::regprocedure)`).Scan(&blocker); err != nil || !strings.Contains(blocker, "NEW.parent_issue_id IS NULL") {
		t.Fatalf("record_issue_stage_blockers missing top-level skip, error = %v, def = %s", err, blocker)
	}
	if err := pool.QueryRow(ctx, `SELECT pg_get_functiondef('rollup_task_usage_hourly_window(timestamptz,timestamptz)'::regprocedure)`).Scan(&rollup); err != nil || !strings.Contains(rollup, "rollup_task_usage_hourly_batch") {
		t.Fatalf("rollup_task_usage_hourly_window missing batched hour-key recompute, error = %v, def = %s", err, rollup)
	}
	var batch string
	if err := pool.QueryRow(ctx, `SELECT pg_get_functiondef('rollup_task_usage_hourly_batch(timestamptz,timestamptz,integer)'::regprocedure)`).Scan(&batch); err != nil || !strings.Contains(batch, "dirty_hour_keys") {
		t.Fatalf("rollup_task_usage_hourly_batch missing hour-key recompute, error = %v, def = %s", err, batch)
	}
}

func assertBlockerAndQuotaShape(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	assertRelation(t, ctx, pool, "issue_blocker")
	assertIndexValid(t, ctx, pool, "issue_blocker_unique")
	assertIndexValid(t, ctx, pool, "issue_blocker_reverse")
	assertRelation(t, ctx, pool, "app_tool_call_quota_period")
	assertIndexValid(t, ctx, pool, "uq_app_tool_call_quota_period_scope")
	assertIndexValid(t, ctx, pool, "idx_app_tool_call_workspace_metered")
	assertIndexValid(t, ctx, pool, "idx_agent_task_queue_doc")
	var handoff string
	if err := pool.QueryRow(ctx, `
		SELECT column_default
		FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND table_name = 'squad'
		  AND column_name = 'handoff_mode'
	`).Scan(&handoff); err != nil || !strings.Contains(handoff, "leader") {
		t.Fatalf("squad.handoff_mode default = %q, error = %v", handoff, err)
	}
	var docID bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'agent_task_queue'
			  AND column_name = 'doc_id'
		)
	`).Scan(&docID); err != nil || !docID {
		t.Fatalf("agent_task_queue.doc_id present = %t, error = %v", docID, err)
	}
}

func assertSquadUsageShape(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, column := range []struct{ table, name string }{
		{"task_usage_hourly", "squad_id"},
		{"task_usage_hourly_dirty", "squad_id"},
		{"agent_task_queue", "usage_squad_id"},
	} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = $1
				  AND column_name = $2
			)
		`, column.table, column.name).Scan(&present); err != nil || !present {
			t.Fatalf("%s.%s present = %t, error = %v", column.table, column.name, present, err)
		}
	}
	assertIndexValid(t, ctx, pool, "uq_task_usage_hourly_squad_key_idx")
	assertIndexValid(t, ctx, pool, "uq_task_usage_hourly_dirty_squad_key_idx")
	assertIndexValid(t, ctx, pool, "idx_task_usage_hourly_workspace_squad_time")
}

func assertRelation(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil || !exists {
		t.Fatalf("relation %s exists = %t, error = %v", name, exists, err)
	}
}

func assertIndexAbsent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema()
			  AND c.relname = $1
		)
	`, name).Scan(&exists); err != nil || exists {
		t.Fatalf("index %s still exists = %t, error = %v", name, exists, err)
	}
}

func assertIndexValid(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) {
	t.Helper()
	var valid bool
	if err := pool.QueryRow(ctx, `
		SELECT i.indisvalid
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema()
		  AND c.relname = $1
	`, name).Scan(&valid); err != nil || !valid {
		t.Fatalf("index %s valid = %t, error = %v", name, valid, err)
	}
}

func assertQuestionSkillAndParkedStatus(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, column := range []struct{ table, name string }{
		{"comment", "question"},
		{"comment", "question_answer"},
		{"comment", "question_answered_at"},
		{"comment", "question_answer_comment_id"},
		{"skill", "visibility"},
		{"skill", "visible_to"},
		{"issue_status", "parks_agent"},
		{"issue_status", "parks_agent_disabled_at"},
	} {
		var present bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = $1
				  AND column_name = $2
			)`, column.table, column.name).Scan(&present); err != nil || !present {
			t.Fatalf("%s.%s present = %t, error = %v", column.table, column.name, present, err)
		}
	}
	assertIndexValid(t, ctx, pool, "idx_comment_delegated_failure_unsettled_task")
	assertCommentDeliveryAndLaterUpstream(t, ctx, pool)
}

func assertCommentDeliveryAndLaterUpstream(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	assertRelation(t, ctx, pool, "comment_delivery_obligation")
	assertIndexValid(t, ctx, pool, "uq_comment_delivery_obligation_target")
	assertIndexValid(t, ctx, pool, "idx_comment_delivery_obligation_due")
	assertIndexValid(t, ctx, pool, "idx_comment_delivery_obligation_workspace_issue")
	assertIndexValid(t, ctx, pool, "idx_comment_delivery_obligation_agent")
	assertIndexValid(t, ctx, pool, "idx_runtime_rate_limit_workspace_id")
	var parksNullable, hasScheduleChanged string
	if err := pool.QueryRow(ctx, `
		SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND table_name = 'issue_status'
		  AND column_name = 'parks_agent'
	`).Scan(&parksNullable); err != nil || parksNullable != "YES" {
		t.Fatalf("issue_status.parks_agent nullable = %q, error = %v", parksNullable, err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND table_name = 'autopilot_trigger'
		  AND column_name = 'schedule_changed_at'
	`).Scan(&hasScheduleChanged); err != nil || hasScheduleChanged == "" {
		t.Fatalf("autopilot_trigger.schedule_changed_at present = %q, error = %v", hasScheduleChanged, err)
	}
}

func assertUniqueLedgerPrefixes(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]string{}
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			t.Fatal(err)
		}
		prefix, _, ok := strings.Cut(version, "_")
		if !ok {
			continue
		}
		number, err := strconv.Atoi(prefix)
		if err != nil || number < 129 {
			continue
		}
		if previous, exists := seen[prefix]; exists {
			t.Errorf("schema_migrations versions %s and %s share numeric prefix %s", previous, version, prefix)
		}
		seen[prefix] = version
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func insertChannelIssue(t *testing.T, ctx context.Context, pool *pgxpool.Pool, origin string) {
	t.Helper()
	userID := insertRequiredRow(t, ctx, pool, "user", map[string]string{
		"name":  "'Origin Upgrade'",
		"email": "'" + origin + "-" + fmt.Sprint(time.Now().UnixNano()) + "@example.com'",
	})
	workspaceID := insertRequiredRow(t, ctx, pool, "workspace", map[string]string{
		"name": "'Origin Upgrade'",
		"slug": "'" + origin + "-" + fmt.Sprint(time.Now().UnixNano()) + "'",
	})
	insertRequiredRow(t, ctx, pool, "issue", map[string]string{
		"workspace_id": "'" + workspaceID + "'",
		"title":        "'channel origin'",
		"creator_type": "'member'",
		"creator_id":   "'" + userID + "'",
		"origin_type":  "'" + origin + "'",
	})
}

func insertRequiredRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table string, known map[string]string) string {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT column_name, udt_name, is_nullable, column_default IS NOT NULL
		FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1
		ORDER BY ordinal_position
	`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols, vals []string
	for rows.Next() {
		var name, udt, nullable string
		var hasDefault bool
		if err := rows.Scan(&name, &udt, &nullable, &hasDefault); err != nil {
			t.Fatal(err)
		}
		if expr, ok := known[name]; ok {
			cols = append(cols, pgx.Identifier{name}.Sanitize())
			vals = append(vals, expr)
			continue
		}
		if nullable == "YES" || hasDefault {
			continue
		}
		cols = append(cols, pgx.Identifier{name}.Sanitize())
		vals = append(vals, literalForRequiredColumn(t, name, udt))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var id string
	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING id",
		pgx.Identifier{table}.Sanitize(), strings.Join(cols, ", "), strings.Join(vals, ", "))
	if err := pool.QueryRow(ctx, query).Scan(&id); err != nil {
		t.Fatalf("insert %s: %v\n%s", table, err, query)
	}
	return id
}

func literalForRequiredColumn(t *testing.T, name, udt string) string {
	t.Helper()
	switch udt {
	case "uuid":
		return "'00000000-0000-4000-8000-0000000000ab'"
	case "text", "varchar":
		return "'x'"
	case "jsonb":
		return "'{}'"
	case "bool":
		return "false"
	case "int2", "int4", "int8":
		return "0"
	case "float4", "float8":
		return "0"
	case "timestamptz", "timestamp":
		return "now()"
	default:
		t.Fatalf("required column %s has unsupported type %s", name, udt)
		return ""
	}
}

func newOriginSandbox(t *testing.T) (context.Context, *pgxpool.Pool, string) {
	t.Helper()
	admin := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	schema := fmt.Sprintf("origin_up_%d_%d", time.Now().UnixNano(), rand.Uint32())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer dropCancel()
		_, _ = admin.Exec(dropCtx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
	})
	return ctx, openTestPoolWithSearchPath(t, schema), schema
}

func openPoolURL(t *testing.T, dbURL string) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func databaseURLFor(t *testing.T, name string) string {
	t.Helper()
	parsed, err := url.Parse(testDatabaseURL())
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

func testLockKey() int64 {
	return int64(rand.Uint64()&0x7fffffffffffffff) | 1
}
