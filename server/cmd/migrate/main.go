package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/attributionbackfill"
	"github.com/multica-ai/multica/server/internal/chatoriginbackfill"
	"github.com/multica-ai/multica/server/internal/dbstartup"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/migrations"
	"github.com/multica-ai/multica/server/internal/taskusagebackfill"
)

// preMigrationHook runs work that must happen before a specific migration is
// applied in the direction whose hook map selected it. Hooks are idempotent and
// must not depend on the migration loop's session-pinned advisory lock
// — they run on the pool, not on the loop's pinned conn, so they can
// safely acquire other session-level locks (e.g. advisory lock 4246
// for the task_usage hourly rollup).
//
// Returning an error aborts the migration run. The corresponding migration is
// not added to (up) or removed from (down) schema_migrations, so the next run
// retries the hook + migration.
type preMigrationHook func(ctx context.Context, pool *pgxpool.Pool) error

// migrationCondition decides whether a pending migration's SQL should execute.
// A false result still records the migration as applied (or rolled back), which
// lets one migration encode environment-specific DDL without blocking later
// versions. Conditions must be read-only and idempotent; schema changes belong
// in the migration file so they remain visible to review and rollback tooling.
type migrationCondition func(ctx context.Context, conn *pgxpool.Conn) (apply bool, reason string, err error)

// usableIndexRequirement describes the exact index shape that may replace a
// fallback. Checking only extension or relation existence is unsafe: historical
// pg_bigm migrations swallowed CREATE INDEX errors, and an interrupted
// concurrent build can leave an INVALID relation with the expected name.
type usableIndexRequirement struct {
	IndexRegclass string
	TableRegclass string
	AccessMethod  string
	OperatorClass string
	Expression    string
	Extension     string
}

var commentContentBigramIndex = usableIndexRequirement{
	IndexRegclass: "public.idx_comment_content_bigm",
	TableRegclass: "public.comment",
	AccessMethod:  "gin",
	OperatorClass: "gin_bigm_ops",
	Expression:    "lower(content)",
	Extension:     "pg_bigm",
}

// Migrations 036 and 039 built these bigram indexes on the same expressions as
// migrations 138, 141 and 142's trigram fallbacks. Title and description search
// only uses LOWER(...) LIKE, which either opclass serves.
var issueTitleBigramIndex = usableIndexRequirement{
	IndexRegclass: "public.idx_issue_title_bigm",
	TableRegclass: "public.issue",
	AccessMethod:  "gin",
	OperatorClass: "gin_bigm_ops",
	Expression:    "lower(title)",
	Extension:     "pg_bigm",
}

var projectTitleBigramIndex = usableIndexRequirement{
	IndexRegclass: "public.idx_project_title_bigm",
	TableRegclass: "public.project",
	AccessMethod:  "gin",
	OperatorClass: "gin_bigm_ops",
	Expression:    "lower(title)",
	Extension:     "pg_bigm",
}

var projectDescriptionBigramIndex = usableIndexRequirement{
	IndexRegclass: "public.idx_project_description_bigm",
	TableRegclass: "public.project",
	AccessMethod:  "gin",
	OperatorClass: "gin_bigm_ops",
	Expression:    "lower(COALESCE(description, ''::text))",
	Extension:     "pg_bigm",
}

// extensionOperatorClass names an operator class a migration writes literally
// into a CREATE INDEX, together with the extension that must own it. A
// migration cannot both build concurrently and swallow a missing extension in a
// DO ... EXCEPTION block, so the ones that need an optional opclass are gated on
// this instead.
type extensionOperatorClass struct {
	AccessMethod  string
	OperatorClass string
	Extension     string
}

// pgBigmOperatorClass gates migrations that build optional pg_bigm indexes.
// pg_bigm ships with neither core Postgres nor the pgvector image CI and
// self-hosted deployments run, so those migrations must remain safe when the
// operator class is unavailable.
var pgBigmOperatorClass = extensionOperatorClass{
	AccessMethod:  "gin",
	OperatorClass: "gin_bigm_ops",
	Extension:     "pg_bigm",
}

// preMigrationHooks wires migration version → hook. The version key is
// the file basename without the `.up.sql` suffix, matching what
// `migrations.ExtractVersion` returns.
//
// MUL-2957: the v0.3.4 → current direct-upgrade path needs the hourly
// rollup seeded BEFORE migration 103 evaluates its fail-closed lag
// guard, because at `cmd/migrate up` time the server has not yet
// started so neither the legacy pg_cron job nor the new app scheduler
// can advance the watermark. The hook runs the same idempotent
// monthly-slice backfill that
// `cmd/backfill_task_usage_hourly` exposes to operators.
//
// MUL-4897 / GH #5544: migration 198 VALIDATEs the strict attribution
// constraint installed by 197, which drops migration 190's
// originator_source IS NULL exemption. Self-hosted databases never ran the
// out-of-band backfill that Multica's cloud did, so their legacy rows make
// 198 fail closed and the backend refuses to start. The hook reconciles
// those rows (accountable_user_id := originator_user_id) idempotently BEFORE
// VALIDATE, so a stuck-at-197 instance auto-heals on `migrate up` with no
// manual SQL. A higher-numbered migration cannot help — the instance never
// reaches a version above the failing 198.
//
// GH #6388: migration 257 builds a replacement unique index concurrently. A
// failed build can leave an INVALID relation that IF NOT EXISTS would otherwise
// mistake for a successful retry. The hook removes only that invalid leftover;
// migration 257 can then rebuild it while the valid v1 index remains in place.
//
// MUL-5823: migration 261 replaces the terminal-task partial index the same
// way, so it carries the same hazard — an INVALID v2 leftover recorded as
// success would let migration 262 drop the still-valid v1, leaving all four
// dashboard rollups on a full table scan.
// concurrentIndexCleanups maps a migration version to the index it builds with
// CREATE INDEX CONCURRENTLY. Every entry gets an invalid-index cleanup hook, so
// an interrupted build cannot be mistaken for success on retry.
//
// The mapping is data rather than individual hand-written hook registrations so a
// test can check each entry against the index its migration file actually
// creates — a typo here would be invisible at runtime, because a hook that names
// a nonexistent index is a silent no-op.
//
// MUL-5999: migrations 273–277 each build one index concurrently, three of them
// on hot tables (agent_task_queue is the largest table in the database). They
// carry the same hazard as 257 / 261: an interrupted build leaves an INVALID
// index of the same name, `IF NOT EXISTS` then skips the rebuild, the runner
// records the migration as applied, and the queries that need the index silently
// stay on a full scan — the exact regression these migrations exist to fix.
//
// MUL-6288: registration used to be opt-in per batch, so 316 / 317 / 326 / 328 /
// 330 / 331 shipped without a hook and the hazard came back. The map is now
// total — every up migration that builds an index concurrently is listed, the
// same invariant `concurrentDownIndexCleanups` already holds for rollbacks — and
// TestEveryConcurrentUpBuildHasCleanup fails the build if a new migration is
// added without its entry. Registering the already-applied historical
// migrations costs one to_regclass lookup each, and only on a database where
// they are still pending: a fresh self-hosted install, which is exactly where an
// interrupted build would otherwise leave a permanently unusable index.
var concurrentIndexCleanups = map[string]string{
	"1054_project_member_chat_workspace_idx":                    "idx_project_member_chat_workspace",
	"1051_agent_task_queue_claim_rank_idx":                      "idx_agent_task_queue_claim_rank",
	"1048_project_member_chat_checkin_due_idx":                  "idx_project_member_chat_checkin_due",
	"1046_agent_task_queue_issue_unfinished_idx":                "idx_agent_task_queue_issue_unfinished",
	"1043_user_passkey_ceremony_user_idx":                       "idx_user_passkey_ceremony_user",
	"1042_user_passkey_user_idx":                                "idx_user_passkey_user",
	"1038_auth_login_challenge_expires_idx":                     "idx_auth_login_challenge_expires",
	"1037_auth_login_challenge_user_idx":                        "idx_auth_login_challenge_user",
	"1027_agent_task_queue_runtime_unfinished_idx":              "idx_agent_task_queue_runtime_unfinished",
	"992_storage_cleanup_preview_created_at_idx":                "idx_storage_cleanup_preview_created_at",
	"1032_project_channel_session":                              "project_channel_session_idx",
	"990_agent_task_queue_active_session_idx":                   "idx_agent_task_queue_active_session",
	"989_qoder_session_cleanup_workspace_idx":                   "idx_qoder_session_cleanup_workspace",
	"986_qoder_session_cleanup_due_idx":                         "idx_qoder_session_cleanup_due",
	"985_qoder_session_cleanup_dedupe_idx":                      "uq_qoder_session_cleanup_session",
	"983_activity_log_project_feed_idx":                         "idx_activity_log_project_feed",
	"982_agent_task_queue_agent_completed_activity_idx":         "idx_agent_task_queue_agent_completed_activity",
	"951_issue_wakeup_pr_checks_index":                          "idx_issue_wakeup_pr_checks_issue",
	"905_workspace_invitation_workspace_idx":                    "idx_workspace_invitation_workspace",
	"904_feedback_workspace_idx":                                "idx_feedback_workspace",
	"873_inbox_archived_by_issue_idx":                           "idx_inbox_archived_by_issue",
	"868_attachment_issue_workspace_idx":                        "idx_attachment_issue_workspace",
	"861_secret_finding_issue_idx":                              "idx_secret_finding_issue",
	"860_secret_finding_workspace_status_idx":                   "idx_secret_finding_workspace_status",
	"859_secret_finding_comment_fingerprint_idx":                "uq_secret_finding_comment_fingerprint",
	"857_comment_delivery_obligation_agent_idx":                 "idx_comment_delivery_obligation_agent",
	"856_comment_delivery_obligation_workspace_issue_idx":       "idx_comment_delivery_obligation_workspace_issue",
	"851_runtime_rate_limit_workspace_idx":                      "idx_runtime_rate_limit_workspace_id",
	"850_comment_delivery_obligation_due_idx":                   "idx_comment_delivery_obligation_due",
	"849_comment_delivery_obligation_unique_idx":                "uq_comment_delivery_obligation_target",
	"847_autopilot_run_triggered_at_idx":                        "idx_autopilot_run_triggered_at",
	"840_comment_delegated_failure_unsettled_task_idx":          "idx_comment_delegated_failure_unsettled_task",
	"838_task_usage_task_covering_idx":                          "idx_task_usage_task_covering",
	"837_issue_child_event_parent_idx":                          "idx_issue_child_event_parent",
	"836_issue_child_event_child_idx":                           "idx_issue_child_event_child",
	"835_issue_unread_issue_idx":                                "idx_issue_unread_issue",
	"834_task_supplement_issue_idx":                             "idx_task_supplement_issue",
	"833_task_supplement_capability_issue_idx":                  "idx_task_supplement_capability_issue",
	"832_activity_log_status_changed_idx":                       "idx_activity_log_status_changed",
	"831_cli_login_code_consumed_idx":                           "idx_cli_login_code_consumed",
	"830_cli_login_code_unredeemed_expires_idx":                 "idx_cli_login_code_unredeemed_expires",
	"829_cli_login_code_user_idx":                               "idx_cli_login_code_user",
	"828_cli_login_code_challenge_idx":                          "idx_cli_login_code_challenge",
	"824_agent_active_name_unique_idx":                          "agent_workspace_active_name_unique",
	"823_github_pr_check_run_incomplete_idx":                    "idx_github_pull_request_check_run_incomplete",
	"822_github_pr_open_draft_idx":                              "idx_github_pull_request_open_draft",
	"820_issue_wakeup_pr_conflicts_index":                       "idx_issue_wakeup_pr_conflicts_issue",
	"817_lark_app_connection_workspace_idx":                     "idx_lark_app_connection_workspace",
	"816_channel_chat_session_binding_chat_idx":                 "idx_channel_chat_session_binding_chat",
	"815_lark_app_connection_owner_ws_idx":                      "uq_lark_app_connection_owner_ws",
	"813_mcp_call_log_user_idx":                                 "idx_mcp_call_log_user",
	"812_mcp_oauth_grant_user_id_idx":                           "idx_mcp_oauth_grant_user_id",
	"811_mcp_oauth_token_user_idx":                              "idx_mcp_oauth_token_user",
	"810_mcp_oauth_auth_code_user_idx":                          "idx_mcp_oauth_auth_code_user",
	"809_mcp_oauth_auth_code_workspace_idx":                     "idx_mcp_oauth_auth_code_workspace",
	"808_personal_access_token_workspace_idx":                   "idx_personal_access_token_workspace",
	"807_mcp_call_log_ws_created_idx":                           "idx_mcp_call_log_ws_created",
	"806_mcp_call_log_created_at_idx":                           "idx_mcp_call_log_created_at",
	"805_mcp_call_log_ws_user_created_idx":                      "idx_mcp_call_log_ws_user_created",
	"802_mcp_oauth_auth_code_expires_idx":                       "idx_mcp_oauth_auth_code_expires",
	"801_mcp_oauth_token_workspace_idx":                         "idx_mcp_oauth_token_workspace",
	"800_mcp_oauth_grant_workspace_idx":                         "idx_mcp_oauth_grant_workspace",
	"799_mcp_oauth_grant_user_idx":                              "idx_mcp_oauth_grant_user",
	"798_mcp_oauth_token_grant_idx":                             "idx_mcp_oauth_token_grant",
	"797_mcp_oauth_token_hash_idx":                              "uq_mcp_oauth_token_hash",
	"793_doc_folder_owner_idx":                                  "doc_folder_owner_private_idx",
	"792_doc_owner_idx":                                         "doc_owner_private_idx",
	"789_agent_task_queue_agent_active_index":                   "idx_agent_task_queue_agent_active",
	"788_issue_notify_cursor_workspace_idx":                     "idx_issue_notify_cursor_workspace_id",
	"787_issue_notify_cursor_pending_idx":                       "idx_issue_notify_cursor_pending_since",
	"784_project_folder_parent_name_idx":                        "uq_project_folder_parent_name",
	"780_comment_issue_pinned_idx":                              "comment_issue_pinned_idx",
	"778_chat_pinned_agent_user_idx":                            "idx_chat_pinned_agent_user",
	"777_plugin_storage_user_scope_idx":                         "idx_plugin_storage_user_scope",
	"776_member_search_access_user_idx":                         "idx_member_search_access_user",
	"775_notification_preference_user_idx":                      "idx_notification_preference_user",
	"774_pinned_item_user_idx":                                  "idx_pinned_item_user",
	"773_issue_unread_user_idx":                                 "idx_issue_unread_user",
	"772_cloud_agent_connection_owner_idx":                      "idx_cloud_agent_connection_owner",
	"771_daemon_token_owner_idx":                                "idx_daemon_token_owner",
	"770_task_token_user_idx":                                   "idx_task_token_user",
	"767_agent_task_queue_cancelled_by_idx":                     "idx_agent_task_queue_cancelled_by",
	"766_account_deletion_due_idx":                              "idx_account_deletion_due",
	"765_account_deletion_user_idx":                             "uq_account_deletion_user",
	"758_verification_code_lockout_email_idx":                   "uq_verification_code_lockout_email",
	"753_agent_task_queue_doc_idx":                              "idx_agent_task_queue_doc",
	"749_app_tool_call_quota_period_scope_idx":                  "uq_app_tool_call_quota_period_scope",
	"751_app_tool_call_workspace_metered_idx":                   "idx_app_tool_call_workspace_metered",
	"736_task_usage_hourly_squad_uq_idx":                        "uq_task_usage_hourly_squad_key_idx",
	"737_task_usage_hourly_dirty_squad_uq_idx":                  "uq_task_usage_hourly_dirty_squad_key_idx",
	"738_task_usage_hourly_workspace_squad_idx":                 "idx_task_usage_hourly_workspace_squad_time",
	"744_issue_blocker_unique":                                  "issue_blocker_unique",
	"745_issue_blocker_reverse":                                 "issue_blocker_reverse",
	"733_comment_idempotency_receipt_key":                       "uq_comment_idempotency_receipt_key",
	"734_comment_idempotency_receipt_created":                   "idx_comment_idempotency_receipt_created",
	"729_remote_app_connection_workspace_idx":                   "uq_remote_app_connection_owner_ws",
	"720_remote_app_oauth_client_idx":                           "uq_remote_app_oauth_client_app_redirect",
	"721_remote_app_connection_owner_idx":                       "uq_remote_app_connection_owner",
	"676_chat_wakeup_due_idx":                                   "idx_chat_wakeup_due",
	"677_chat_wakeup_session_idx":                               "idx_chat_wakeup_session",
	"678_chat_wakeup_requester_idx":                             "idx_chat_wakeup_requester",
	"680_entitlement_limit_overage_scope_idx":                   "uq_entitlement_limit_overage_scope",
	"682_project_folder_name_idx":                               "uq_project_folder_workspace_name",
	"684_entitlement_feature_attempt_scope_idx":                 "uq_entitlement_feature_attempt_scope",
	"686_doc_folder_pkey_index":                                 "doc_folder_pkey_idx",
	"688_doc_pkey_index":                                        "doc_pkey_idx",
	"690_doc_version_pkey_index":                                "doc_version_pkey_idx",
	"692_doc_folder_workspace_idx":                              "doc_folder_workspace_idx",
	"693_doc_workspace_idx":                                     "doc_workspace_idx",
	"694_doc_version_workspace_idx":                             "doc_version_workspace_idx",
	"696_inbox_item_active_shown_idx":                           "idx_inbox_active_shown",
	"698_autopilot_run_idempotency_key_idx":                     "uq_autopilot_run_idempotency_key",
	"701_member_search_access_pkey_index":                       "member_search_access_pkey_idx",
	"704_doc_comment_pkey_index":                                "doc_comment_pkey_idx",
	"706_doc_comment_doc_idx":                                   "doc_comment_doc_idx",
	"707_doc_comment_workspace_idx":                             "doc_comment_workspace_idx",
	"708_attachment_workspace_size_idx":                         "idx_attachment_workspace_size",
	"712_dashboard_range_view_scope_idx":                        "uq_dashboard_range_view_scope",
	"714_doc_collab_state_pkey_index":                           "doc_collab_state_pkey_idx",
	"716_doc_revision_pkey_index":                               "doc_revision_pkey_idx",
	"724_issue_description_collab_state_pkey_index":             "issue_description_collab_state_pkey_idx",
	"726_issue_description_revision_pkey_index":                 "issue_description_revision_pkey_idx",
	"671_weixin_account_state_unique_index":                     "weixin_account_state_pkey",
	"669_weixin_login_session_unique_index":                     "weixin_login_session_pkey",
	"666_weixin_login_expiry_idx":                               "weixin_login_expiry_idx",
	"662_chat_task_supplement_message":                          "uq_chat_task_supplement_message",
	"663_chat_task_supplement_task":                             "idx_chat_task_supplement_task",
	"664_chat_task_supplement_workspace":                        "idx_chat_task_supplement_workspace",
	"654_chat_submission_receipt_key":                           "uq_chat_submission_receipt_key",
	"655_chat_submission_receipt_workspace":                     "idx_chat_submission_receipt_workspace",
	"651_task_context_receipt_issue_idx":                        "idx_task_context_receipt_issue",
	"650_task_context_receipt_workspace_idx":                    "idx_task_context_receipt_workspace",
	"648_project_subscriber_user_idx":                           "idx_project_subscriber_workspace_user",
	"645_issue_member_creator_index":                            "idx_issue_workspace_member_creator",
	"644_issue_requester_index":                                 "idx_issue_workspace_requester",
	"642_issue_environment_config_issue_idx":                    "idx_issue_environment_config_issue",
	"641_issue_environment_command_logs_idx":                    "idx_issue_environment_command_logs",
	"640_issue_environment_command_issue_idx":                   "idx_issue_environment_command_issue",
	"639_issue_environment_command_pending_idx":                 "idx_issue_environment_command_pending",
	"635_issue_environment_issue_idx":                           "idx_issue_environment_issue",
	"634_issue_environment_task_key_idx":                        "uq_issue_environment_task_key",
	"632_project_member_user_idx":                               "idx_project_member_workspace_user",
	"628_app_action_request_chat_idx":                           "idx_app_action_request_chat",
	"627_app_tool_call_issue_idx":                               "idx_app_tool_call_issue",
	"626_app_action_request_task_idx":                           "idx_app_action_request_task",
	"625_app_tool_call_workspace_idx":                           "idx_app_tool_call_workspace",
	"624_app_action_request_pending_idx":                        "idx_app_action_request_pending",
	"623_app_action_request_issue_idx":                          "idx_app_action_request_issue",
	"622_app_action_rule_scope_idx":                             "idx_app_action_rule_scope",
	"621_agent_app_workspace_toolkit_idx":                       "idx_agent_app_workspace_toolkit",
	"620_agent_app_agent_toolkit_idx":                           "idx_agent_app_agent_toolkit",
	"619_workspace_composio_connection_status_idx":              "idx_workspace_composio_connection_status",
	"618_workspace_composio_connection_account_idx":             "idx_workspace_composio_connection_account",
	"613_skill_version_index":                                   "idx_skill_version_skill_version",
	"606_agent_task_queue_runtime_active_index":                 "idx_agent_task_queue_runtime_active",
	"604_wecom_install_session_begin_rate_idx":                  "idx_wecom_install_session_begin_rate",
	"603_wecom_install_session_agent_pending_idx":               "idx_wecom_install_session_agent_pending",
	"602_wecom_install_session_request_idx":                     "idx_wecom_install_session_request",
	"601_wecom_install_session_due_idx":                         "idx_wecom_install_session_due",
	"594_agent_task_process_cleanup_index":                      "idx_agent_task_queue_process_cleanup",
	"563_search_index_change_changed_at_index":                  "idx_search_index_change_changed_at",
	"562_search_index_change_workspace_index":                   "idx_search_index_change_workspace_xid",
	"552_agent_task_history_page_index":                         "idx_agent_task_queue_history_page",
	"535_github_pr_address_index":                               "idx_github_pull_request_pr_owner_repo",
	"539_task_supplement_request_index":                         "task_supplement_task_request_uidx",
	"540_task_supplement_capability_index":                      "task_supplement_capability_task_uidx",
	"541_task_supplement_comment_index":                         "task_supplement_comment_uidx",
	"546_issue_pr_automation_workspace_index":                   "idx_issue_pr_automation_workspace",
	"547_issue_pull_request_exclusion_workspace_index":          "idx_issue_pull_request_exclusion_workspace",
	"548_task_supplement_comment_task_index":                    "task_supplement_comment_task_uidx",
	"574_issue_workflow_pkey_index":                             "issue_workflow_pkey_uidx",
	"576_issue_workflow_workspace_name_index":                   "idx_issue_workflow_workspace_name",
	"582_issue_workflow_default_index":                          "idx_issue_workflow_workspace_default",
	"554_wakeup_expiry_index":                                   "issue_wakeup_expiry_idx",
	"556_wakeup_system_rule_index":                              "issue_wakeup_system_rule_idx",
	"559_issue_child_event_id":                                  "issue_child_event_id_idx",
	"560_issue_child_event_pending":                             "issue_child_event_pending_idx",
	"566_channel_typing_reaction_id_idx":                        "channel_typing_reaction_id_idx",
	"567_channel_typing_reaction_retry_idx":                     "channel_typing_reaction_retry_idx",
	"568_channel_typing_reaction_gc_idx":                        "channel_typing_reaction_gc_idx",
	"570_channel_typing_quota_idx":                              "channel_typing_reaction_quota_idx",
	"571_channel_typing_expiry_idx":                             "channel_typing_reaction_expiry_idx",
	"572_channel_typing_abandoned_idx":                          "channel_typing_reaction_abandoned_idx",
	"510_wakeup_id":                                             "issue_wakeup_id_idx",
	"511_wakeup_issue":                                          "issue_wakeup_issue_idx",
	"512_wakeup_due":                                            "issue_wakeup_due_idx",
	"513_wakeup_receipt_id":                                     "issue_wakeup_receipt_id_idx",
	"514_wakeup_receipt_key":                                    "issue_wakeup_receipt_key_idx",
	"515_wakeup_receipt_pending":                                "issue_wakeup_receipt_pending_idx",
	"519_wakeup_event_issue":                                    "idx_wakeup_event_issue",
	"521_wakeup_workspace_summary":                              "idx_wakeup_workspace_enabled",
	"522_wakeup_run_lookup":                                     "agent_task_wakeup_lookup_idx",
	"524_wakeup_workspace_history":                              "issue_wakeup_workspace_history_idx",
	"525_wakeup_active_runs":                                    "agent_task_wakeup_active_idx",
	"526_wakeup_terminal_runs":                                  "agent_task_wakeup_terminal_idx",
	"527_wakeup_receipt_expiry":                                 "issue_wakeup_receipt_expiry_idx",
	"529_wakeup_pending_event":                                  "issue_wakeup_pending_event_idx",
	"503_channel_reply_delivery_turn_index":                     "idx_channel_reply_delivery_turn",
	"504_channel_reply_delivery_installation_index":             "idx_channel_reply_delivery_installation",
	"505_channel_reply_delivery_binding_index":                  "idx_channel_reply_delivery_binding",
	"495_issue_to_label_label_id_index":                         "issue_to_label_label_idx",
	"496_chat_session_agent_id_index":                           "idx_chat_session_agent_id",
	"497_agent_task_queue_delegated_failure_evidence_index":     "idx_agent_task_queue_delegated_failure_evidence",
	"498_chat_session_runtime_id_index":                         "idx_chat_session_runtime_id",
	"486_maintenance_job_id_index":                              "idx_maintenance_job_id",
	"487_maintenance_job_idempotency_index":                     "idx_maintenance_job_idempotency",
	"488_maintenance_job_active_index":                          "idx_maintenance_job_active",
	"587_cloud_agent_connection_provider_index":                 "cloud_agent_connection_provider_index",
	"590_member_delegation_day_unique_index":                    "member_delegation_day_user_date_uidx",
	"598_issue_unread_unique_index":                             "issue_unread_workspace_user_issue_uidx",
	"035_task_queue_issue_id_index":                             "idx_agent_task_queue_issue_id",
	"067_task_queue_claim_candidate_index":                      "idx_agent_task_queue_claim_candidates",
	"074_task_usage_updated_at_index":                           "idx_task_usage_updated_at",
	"075_task_usage_created_at_index":                           "idx_task_usage_created_at",
	"078_task_usage_created_at_legacy_index":                    "idx_task_usage_created_at_legacy",
	"080_agent_task_queue_queued_index":                         "idx_agent_task_queue_queued_created_at",
	"106_member_user_workspace_index":                           "idx_member_user_workspace",
	"114_agent_task_queue_running_started_at_index":             "idx_agent_task_queue_running_started_at",
	"115_agent_runtime_last_seen_at_index":                      "idx_agent_runtime_last_seen_at",
	"119_user_created_at_index":                                 "idx_user_created_at",
	"125_agent_task_queue_dispatched_prepare_index":             "idx_agent_task_queue_dispatched_prepare",
	"135_comment_workspace_index":                               "idx_comment_workspace",
	"138_issue_title_trgm_index":                                "idx_issue_title_trgm",
	"139_issue_description_trgm_index":                          "idx_issue_description_trgm",
	"140_comment_content_trgm_index":                            "idx_comment_content_trgm",
	"141_project_title_trgm_index":                              "idx_project_title_trgm",
	"142_project_description_trgm_index":                        "idx_project_description_trgm",
	"143_agent_task_queue_chat_pending_v2":                      "idx_agent_task_queue_chat_pending_v2",
	"153_chat_pinned_agent_user_ws_index":                       "idx_chat_pinned_agent_user_ws",
	"156_chat_session_pinned_index":                             "idx_chat_session_pinned",
	"160_chat_message_input_owner_index":                        "idx_chat_message_input_owner",
	"165_attachment_task_id_index":                              "idx_attachment_task",
	"167_resource_label_namespace_index":                        "issue_label_workspace_type_name_lower_idx",
	"168_resource_label_type_index":                             "issue_label_workspace_type_idx",
	"169_agent_label_lookup_index":                              "agent_to_label_label_idx",
	"170_skill_label_lookup_index":                              "skill_to_label_label_idx",
	"172_agent_system_identity_index":                           "agent_system_identity_unique",
	"177_autopilot_run_webhook_delivery_index":                  "uq_autopilot_run_webhook_delivery",
	"178_webhook_delivery_queue_index":                          "idx_webhook_delivery_queue",
	"181_task_chat_finalize_deferred_index":                     "idx_task_chat_finalize_deferred",
	"183_chat_draft_restore_index":                              "idx_chat_draft_restore_session",
	"187_autopilot_rule_version_index":                          "idx_autopilot_rule_version_active",
	"192_issue_properties_gin_index":                            "idx_issue_properties_gin",
	"194_issue_property_workspace_name_index":                   "idx_issue_property_ws_name",
	"195_issue_property_workspace_index":                        "idx_issue_property_workspace",
	"200_inbox_archived_listing_index":                          "idx_inbox_recipient_archived_created",
	"201_inbox_active_by_issue_index":                           "idx_inbox_active_by_issue",
	"203_issue_workspace_assignee_index":                        "idx_issue_workspace_assignee",
	"204_issue_workspace_parent_index":                          "idx_issue_workspace_parent",
	"205_issue_workspace_position_index":                        "idx_issue_workspace_position",
	"208_client_usage_daily_unique_index":                       "client_usage_daily_identity_date_uidx",
	"210_client_usage_daily_query_index":                        "client_usage_daily_activity_client_user_idx",
	"211_client_usage_daily_workspace_index":                    "client_usage_daily_workspace_idx",
	"215_chat_session_project_index":                            "idx_chat_session_project",
	"217_vcs_connection_workspace_index":                        "idx_vcs_connection_workspace",
	"218_vcs_pull_request_workspace_index":                      "idx_vcs_pull_request_workspace",
	"219_vcs_pull_request_connection_index":                     "idx_vcs_pull_request_connection",
	"220_issue_vcs_pull_request_pr_index":                       "idx_issue_vcs_pull_request_pr",
	"221_vcs_commit_status_lookup_index":                        "idx_vcs_commit_status_lookup",
	"223_github_pr_check_run_pr_ordinal_index":                  "github_pull_request_check_run_pr_ordinal_idx",
	"228_channel_media_pending_object_key_index":                "channel_media_pending_object_storage_key_uidx",
	"230_channel_media_pending_object_claim_index":              "idx_channel_media_pending_object_claim",
	"231_agent_task_queue_terminal_completed_at_index":          "idx_agent_task_queue_terminal_completed_at",
	"232_channel_media_pending_object_due_index":                "idx_channel_media_pending_object_due",
	"233_agent_task_queue_agent_terminal_latest_index":          "idx_agent_task_queue_agent_terminal_latest",
	"238_quick_action_workspace_index":                          "idx_quick_action_workspace_status_usage",
	"241_comment_parent_lookup_index":                           "idx_comment_workspace_issue_parent",
	"244_issue_dependency_issue_index":                          "idx_issue_dependency_issue_id",
	"245_issue_dependency_depends_on_index":                     "idx_issue_dependency_depends_on_issue_id",
	"246_inbox_item_issue_index":                                "idx_inbox_item_issue_id",
	"247_comment_parent_index":                                  "idx_comment_parent_id",
	"248_agent_task_trigger_comment_index":                      "idx_agent_task_queue_trigger_comment_id",
	"255_agent_task_queue_chat_pending_deferred_v3":             "idx_agent_task_queue_chat_pending_v3",
	"257_agent_task_queue_channel_media_pending_unique_v2":      "idx_one_pending_task_per_issue_agent_v2",
	"261_agent_task_queue_terminal_completed_at_v2":             "idx_agent_task_queue_terminal_completed_at_v2",
	"266_issue_view_owner_index":                                "idx_issue_view_owner",
	"267_issue_view_shared_index":                               "idx_issue_view_shared",
	"273_agent_task_queue_runtime_id_index":                     "idx_agent_task_queue_runtime_id",
	"274_task_token_workspace_id_index":                         "idx_task_token_workspace_id",
	"275_task_token_agent_id_index":                             "idx_task_token_agent_id",
	"276_chat_draft_restore_task_id_index":                      "idx_chat_draft_restore_task_id",
	"277_autopilot_run_task_id_index":                           "idx_autopilot_run_task_id",
	"278_agent_task_queue_agent_id_keyset_index":                "idx_agent_task_queue_agent_id_keyset",
	"279_agent_task_queue_issue_id_keyset_index":                "idx_agent_task_queue_issue_id_keyset",
	"281_agent_workspace_id_keyset_index":                       "idx_agent_workspace_id_keyset",
	"282_issue_workspace_id_keyset_index":                       "idx_issue_workspace_id_keyset",
	"283_agent_runtime_workspace_id_keyset_index":               "idx_agent_runtime_workspace_id_keyset",
	"286_plugin_identity_key_index":                             "idx_plugin_identity_key",
	"287_plugin_release_version_index":                          "idx_plugin_release_version",
	"288_plugin_installation_workspace_plugin_index":            "idx_plugin_installation_workspace_plugin_active",
	"289_plugin_contribution_key_index":                         "idx_plugin_contribution_release_key",
	"290_plugin_contribution_ordinal_index":                     "idx_plugin_contribution_release_ordinal",
	"291_plugin_grant_revision_index":                           "idx_plugin_grant_revision",
	"292_plugin_binding_revision_index":                         "idx_plugin_binding_revision",
	"293_plugin_installation_workspace_index":                   "idx_plugin_installation_workspace",
	"295_plugin_artifact_file_index":                            "idx_plugin_artifact_file_release_path",
	"296_plugin_snapshot_revision_index":                        "idx_plugin_snapshot_workspace_revision",
	"297_plugin_execution_task_index":                           "idx_plugin_execution_manifest_task",
	"298_plugin_health_index":                                   "idx_plugin_health_installation_observed",
	"299_agent_task_plugin_manifest_index":                      "idx_agent_task_plugin_execution_manifest",
	"305_dingtalk_group_route_installation_conversation_unique": "idx_dingtalk_group_route_installation_conversation",
	"306_dingtalk_group_route_workspace_index":                  "idx_dingtalk_group_route_workspace",
	"307_dingtalk_group_route_id_unique":                        "idx_dingtalk_group_route_id_unique",
	"384_create_dingtalk_group_presence_identity_index":         "idx_dingtalk_group_presence_installation_conversation",
	"385_create_dingtalk_group_presence_activity_index":         "idx_dingtalk_group_presence_workspace_activity",
	"388_create_dingtalk_bot_identity_installation_index":       "idx_dingtalk_bot_identity_installation",
	"309_agent_runtime_id_index":                                "idx_agent_runtime_id",
	"311_plugin_identity_scoped_key_index":                      "idx_plugin_identity_scoped_key",
	"316_workspace_mcp_server_name_unique":                      "idx_workspace_mcp_server_workspace_name",
	"317_agent_mcp_server_server_index":                         "idx_agent_mcp_server_server",
	"320_plugin_installation_config_revision_index":             "idx_plugin_installation_config_contribution_revision",
	"321_plugin_installation_config_workspace_index":            "idx_plugin_installation_config_workspace",
	"322_plugin_remote_mcp_secret_revision_index":               "idx_plugin_remote_mcp_secret_revision",
	"323_plugin_remote_mcp_secret_workspace_index":              "idx_plugin_remote_mcp_secret_workspace",
	"324_plugin_remote_mcp_one_active_secret_index":             "idx_plugin_remote_mcp_one_active_secret",
	"326_plugin_remote_mcp_oauth_state_expiry_index":            "plugin_remote_mcp_oauth_state_expiry_idx",
	"328_workspace_share_link_id_uidx":                          "workspace_share_link_pkey_uidx",
	"330_workspace_share_link_active_ws_uidx":                   "workspace_share_link_active_ws_uidx",
	"331_workspace_share_link_code_uidx":                        "workspace_share_link_code_uidx",
	"333_issue_status_pkey_index":                               "issue_status_pkey_uidx",
	"335_issue_status_workspace_key_index":                      "idx_issue_status_workspace_key",
	"336_issue_status_workspace_name_index":                     "idx_issue_status_workspace_name_active",
	"343_comment_delegated_failure_pending_index":               "idx_comment_delegated_failure_pending",
	"345_plugin_installation_workspace_key_index":               "idx_plugin_installation_workspace_key",
	"346_plugin_storage_scope_key_index":                        "idx_plugin_storage_scope_key",
	"347_plugin_secret_installation_key_index":                  "idx_plugin_secret_installation_key",
	"349_agent_task_queue_chat_terminal_resume_index":           "idx_agent_task_queue_chat_terminal_resume",
	"350_agent_task_queue_chat_retired_session_index":           "idx_agent_task_queue_chat_retired_session",
	"353_autopilot_quota_period_scope_index":                    "uq_autopilot_quota_period_scope",
	"354_autopilot_quota_reservation_id_index":                  "autopilot_quota_reservation_pkey_uidx",
	"355_autopilot_quota_reservation_key_index":                 "uq_autopilot_quota_reservation_key",
	"356_autopilot_run_quota_reservation_index":                 "uq_autopilot_run_quota_reservation",
	"357_webhook_delivery_replay_idempotency_index":             "uq_webhook_delivery_replay_idempotency",
	"358_autopilot_quota_reservation_state_index":               "idx_autopilot_quota_reservation_state",
	"361_issue_last_activity_index":                             "idx_issue_workspace_last_activity",
	"363_plugin_invocation_installation_index":                  "idx_plugin_invocation_installation_created",
	"364_plugin_invocation_created_at_index":                    "idx_plugin_invocation_created_at",
	"378_channel_chat_context_generation_key":                   "channel_chat_context_generation_session_revision_idx",
	"390_agent_task_queue_dispatched_reclaim_v2_index":          "idx_agent_task_queue_dispatched_reclaim_v2",
	"393_plugin_package_workspace_key_index":                    "idx_plugin_package_workspace_key",
	"394_plugin_package_version_unique_index":                   "idx_plugin_package_version_unique",
	"395_plugin_package_version_package_index":                  "idx_plugin_package_version_package",
	"396_plugin_package_file_path_index":                        "idx_plugin_package_file_path",
	"397_plugin_installation_package_version_index":             "idx_plugin_installation_package_version",
	"398_issue_workspace_status_position_index":                 "idx_issue_workspace_status_position",
	"400_plugin_hook_schedule_installation_key_index":           "idx_plugin_hook_schedule_installation_key",
	"401_plugin_hook_schedule_enabled_index":                    "idx_plugin_hook_schedule_enabled",
	"408_issue_source_context_id_index":                         "idx_issue_source_context_id",
	"409_issue_source_context_issue_index":                      "idx_issue_source_context_issue",
	"410_issue_source_context_origin_task_index":                "idx_issue_source_context_origin_task",
	"411_attachment_source_context_index":                       "idx_attachment_source_context",
	"412_issue_source_context_object_intent_key_index":          "idx_issue_source_context_object_intent_key",
	"413_issue_source_context_object_intent_due_index":          "idx_issue_source_context_object_intent_due",
	"414_issue_source_context_object_intent_context_index":      "idx_issue_source_context_object_intent_context",
	"416_seat_capacity_operation_token_index":                   "idx_seat_capacity_outbox_operation_token",
	"418_seat_capacity_due_index":                               "idx_seat_capacity_outbox_due",
	"419_seat_capacity_share_join_index":                        "idx_seat_capacity_outbox_share_join",
	"421_channel_chat_active_route_index":                       "idx_channel_chat_session_binding_active_route",
	"423_channel_task_delivery_pkey_index":                      "channel_task_delivery_pkey",
	"426_channel_outbound_message_id_index":                     "idx_channel_outbound_message_id",
	"428_channel_task_delivery_binding_index":                   "idx_channel_task_delivery_binding",
	"429_channel_task_delivery_installation_index":              "idx_channel_task_delivery_installation",
	"430_channel_outbound_message_binding_index":                "idx_channel_outbound_message_binding_route",
	"438_agent_runtime_online_last_seen_index":                  "idx_agent_runtime_online_last_seen",
	"439_agent_runtime_offline_last_seen_index":                 "idx_agent_runtime_offline_last_seen",
	"440_github_pr_head_sha_index":                              "idx_github_pull_request_head_sha",
	"443_issue_project_status_index":                            "idx_issue_project_status",
	"445_comment_delegated_failure_unsettled_index":             "idx_comment_delegated_failure_unsettled",
	"446_issue_properties_bigm_index":                           "idx_issue_properties_bigm",
	"452_agent_task_pending_thread_unique":                      "idx_one_pending_task_per_issue_agent_thread",
	"459_chat_message_assistant_task_index":                     "idx_chat_message_assistant_task",
	"460_agent_task_queue_autopilot_run_created_at_index":       "idx_agent_task_queue_autopilot_run_created_at",
	"465_agent_task_queue_chat_with_session_index":              "idx_agent_task_queue_chat_with_session_created_at",
	"466_activity_log_member_assignee_frequency_index":          "idx_activity_log_member_assignee_frequency",
	"472_agent_task_queue_chat_session_index":                   "idx_agent_task_queue_chat_session",
	"474_dingtalk_bot_identity_workspace_index":                 "idx_dingtalk_bot_identity_workspace",
	"480_instance_telemetry_state_singleton_index":              "instance_telemetry_state_singleton_uidx",
	"482_agent_task_queue_telemetry_started_index":              "idx_agent_task_queue_telemetry_started",
	"484_issue_triage_state_index":                              "idx_issue_triage_state",
	"537_issue_duplicate_of_index":                              "idx_issue_duplicate_of",
	"954_project_chat_session_index":                            "idx_project_chat_session",
	"955_project_checkin_due_index":                             "idx_project_checkin_due",
	"962_github_pr_local_open_workspace_index":                  "idx_github_pull_request_local_open_workspace",
	"963_activity_log_unlinked_workspace_index":                 "idx_activity_log_unlinked_workspace",
}

// concurrentDownIndexCleanups covers every migration whose down direction
// rebuilds an index with CREATE INDEX CONCURRENTLY. An interrupted rollback
// can leave an INVALID relation behind. IF NOT EXISTS would then silently skip
// the retry, while a bare CREATE would stay wedged on "already exists"; both
// cases need direction-specific cleanup before the rollback can retry safely.
var concurrentDownIndexCleanups = map[string]string{
	"1052_drop_agent_task_queue_claim_candidates_index":     "idx_agent_task_queue_claim_candidates",
	"885_drop_redundant_agent_task_queue_issue_id_index":    "idx_agent_task_queue_issue_id",
	"886_drop_redundant_issue_project_index":                "idx_issue_project",
	"887_drop_redundant_issue_workspace_index":              "idx_issue_workspace",
	"888_drop_redundant_agent_runtime_workspace_index":      "idx_agent_runtime_workspace",
	"889_drop_redundant_github_pr_workspace_index":          "idx_github_pull_request_workspace",
	"890_drop_redundant_skill_file_skill_index":             "idx_skill_file_skill",
	"891_drop_redundant_agent_skill_agent_index":            "idx_agent_skill_agent",
	"892_drop_redundant_invocation_target_agent_index":      "agent_invocation_target_agent_id_idx",
	"893_drop_redundant_agent_workspace_index":              "idx_agent_workspace",
	"894_drop_redundant_skill_workspace_index":              "idx_skill_workspace",
	"895_drop_redundant_member_workspace_index":             "idx_member_workspace",
	"896_drop_redundant_squad_member_squad_index":           "idx_squad_member_squad",
	"897_drop_task_usage_hourly_workspace_agent_time_index": "idx_task_usage_hourly_workspace_agent_time",
	"898_drop_issue_first_executed_at_index":                "idx_issue_first_executed_at",
	"899_drop_autopilot_run_status_index":                   "idx_autopilot_run_status",
	"900_drop_sys_cron_exec_failed_recent_index":            "idx_sys_cron_exec_failed_recent",
	"901_drop_agent_task_queue_originator_user_id_index":    "agent_task_queue_originator_user_id_idx",
	"902_drop_agent_task_queue_escalation_for_index":        "idx_agent_task_queue_escalation_for",
	"903_drop_agent_task_wakeup_terminal_index":             "agent_task_wakeup_terminal_idx",
	"870_drop_issue_title_trgm_index":                       "idx_issue_title_trgm",
	"871_drop_project_title_trgm_index":                     "idx_project_title_trgm",
	"872_drop_project_description_trgm_index":               "idx_project_description_trgm",
	"862_drop_redundant_task_usage_task_id_index":           "idx_task_usage_task_id",
	"826_agent_name_unique_rollback_idx":                    "agent_workspace_name_unique",
	"785_project_folder_drop_workspace_name_idx":            "uq_project_folder_workspace_name",
	"740_task_usage_hourly_drop_legacy_key":                 "uq_task_usage_hourly_key",
	"741_task_usage_hourly_dirty_drop_legacy_key":           "uq_task_usage_hourly_dirty_key",
	"730_drop_remote_app_connection_owner_idx":              "uq_remote_app_connection_owner",
	"144_drop_agent_task_queue_chat_pending_v1":             "idx_agent_task_queue_chat_pending",
	"171_drop_legacy_label_namespace_index":                 "issue_label_workspace_name_lower_idx",
	"256_drop_agent_task_queue_chat_pending_v2":             "idx_agent_task_queue_chat_pending_v2",
	"258_drop_pending_issue_agent_v1":                       "idx_one_pending_task_per_issue_agent",
	"262_drop_agent_task_queue_terminal_completed_at_v1":    "idx_agent_task_queue_terminal_completed_at",
	"422_channel_chat_route_history":                        "channel_chat_session_binding_installation_id_channel_chat_i_key",
	"300_drop_redundant_issue_workspace_number_index":       "idx_issue_workspace_number",
	"301_drop_redundant_sys_cron_job_plan_index":            "idx_sys_cron_exec_job_plan",
	"302_drop_redundant_channel_chat_session_binding_index": "idx_channel_chat_session_binding_session",
	"303_drop_redundant_lark_chat_session_binding_index":    "idx_lark_chat_session_binding_session",
	"312_drop_global_plugin_identity_key_index":             "idx_plugin_identity_key",
	"371_comment_content_search_index_strategy":             "idx_comment_content_trgm",
	"375_drop_issue_last_activity_index":                    "idx_issue_workspace_last_activity",
	"391_drop_agent_task_queue_dispatched_prepare_index":    "idx_agent_task_queue_dispatched_prepare",
	"437_drop_agent_runtime_last_seen_at_index":             "idx_agent_runtime_last_seen_at",
	"450_drop_comment_delegated_failure_pending_index":      "idx_comment_delegated_failure_pending",
	"453_drop_pending_issue_agent_unique":                   "idx_one_pending_task_per_issue_agent_v2",
	"548_task_supplement_comment_task_index":                "task_supplement_comment_uidx",
	"454_drop_comment_content_bigm_index":                   "idx_comment_content_bigm",
	"455_drop_comment_content_trgm_index":                   "idx_comment_content_trgm",
	"463_drop_issue_description_bigm_index":                 "idx_issue_description_bigm",
	"464_drop_issue_description_trgm_index":                 "idx_issue_description_trgm",
	"473_drop_agent_task_queue_chat_with_session_index":     "idx_agent_task_queue_chat_with_session_created_at",
	"709_drop_attachment_workspace_index":                   "idx_attachment_workspace",
	"869_drop_attachment_issue_index":                       "idx_attachment_issue",
}

var preMigrationHooks = func() map[string]preMigrationHook {
	hooks := map[string]preMigrationHook{
		"103_drop_legacy_daily_rollups":                         runTaskUsageHourlyHook,
		"198_agent_task_attribution_strict_constraint_validate": runAttributionStrictHook,
		"431_chat_explicit_origin_backfill":                     runChatOriginBackfillHook,
	}
	for version, index := range concurrentIndexCleanups {
		hooks[version] = cleanupInvalidConcurrentIndexHook(index)
	}
	return hooks
}()

var preRollbackHooks = func() map[string]preMigrationHook {
	hooks := make(map[string]preMigrationHook, len(concurrentDownIndexCleanups)+len(sourceContextMigrationVersions)+1)
	for version, index := range concurrentDownIndexCleanups {
		hooks[version] = cleanupInvalidConcurrentIndexHook(index)
	}
	// Source-context indexes are split into one-statement concurrent
	// migrations. Register the guard on every step so a rollback from any
	// partially applied version fails before dropping its first live index.
	for _, version := range sourceContextMigrationVersions {
		hooks[version] = ensureSourceContextRollbackSafe
	}
	hooks["430_channel_outbound_message_binding_index"] = refuseChannelChatRouteHistoryRollback
	return hooks
}()

var sourceContextMigrationVersions = []string{
	"407_issue_source_context",
	"408_issue_source_context_id_index",
	"409_issue_source_context_issue_index",
	"410_issue_source_context_origin_task_index",
	"411_attachment_source_context_index",
	"412_issue_source_context_object_intent_key_index",
	"413_issue_source_context_object_intent_due_index",
	"414_issue_source_context_object_intent_context_index",
}

type rowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func refuseChannelChatRouteHistoryRollback(ctx context.Context, pool *pgxpool.Pool) error {
	return refuseChannelChatRouteHistoryRollbackWith(ctx, pool)
}

func runChatOriginBackfillHook(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := chatoriginbackfill.Hook(ctx, pool, chatoriginbackfill.HookOptions{})
	return err
}

func refuseChannelChatRouteHistoryRollbackWith(ctx context.Context, query rowQuerier) error {
	var channelChatRouteStateExists bool
	if err := query.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM channel_chat_session_binding AS binding
			LEFT JOIN chat_session AS session ON session.id = binding.chat_session_id
			WHERE binding.retired_at IS NOT NULL
			   OR session.explicitly_created_at IS NOT NULL
		)
	`).Scan(&channelChatRouteStateExists); err != nil {
		return fmt.Errorf("check channel chat route state: %w", err)
	}
	if channelChatRouteStateExists {
		return errors.New("cannot roll back channel chat routes after /new has created a channel Chat")
	}
	return nil
}

var upMigrationConditions = map[string]migrationCondition{
	// Preserve applied history; pending 469 is superseded by the bounded expand
	// migration. SaaS backfills separately; self-host converges in 491.
	"469_issue_status_lifecycle_categories": skipMigration("superseded by 478 expansion and 491 convergence (MUL-7365)"),
	// Current search no longer consumes an issue-description GIN. Fresh installs
	// should not build the historical fallback only to retire it at migration 464.
	"139_issue_description_trgm_index": skipMigration("issue description search indexes are retired by migration 464"),
	// Current search no longer consumes a comment-content GIN. Fresh installs
	// should not build the historical fallback only to retire it at migration 455.
	"140_comment_content_trgm_index": skipMigration("comment content search indexes are retired by migration 455"),
	// Existing pg_bigm deployments already have both indexes. Remove the
	// fallback only after proving the preferred index has the exact usable shape;
	// pg_bigm-less self-hosted databases keep trgm and record 371 as a no-op.
	"371_comment_content_search_index_strategy": whenIndexUsable(commentContentBigramIndex),
	// Same rule for the title and description fallbacks: drop each one only
	// where its bigram twin is usable, so pg_bigm-less databases keep their only
	// search index. Rollback rebuilds the fallback unconditionally, restoring
	// the pre-migration state; IF NOT EXISTS makes it a no-op where it was kept.
	"870_drop_issue_title_trgm_index":         whenIndexUsable(issueTitleBigramIndex),
	"871_drop_project_title_trgm_index":       whenIndexUsable(projectTitleBigramIndex),
	"872_drop_project_description_trgm_index": whenIndexUsable(projectDescriptionBigramIndex),
	// The properties prefilter index is an optimization, not a correctness
	// requirement: build it where pg_bigm exists and record a no-op everywhere
	// else, rather than failing the run (and with it backend startup) on every
	// database without the extension.
	"446_issue_properties_bigm_index": whenOperatorClassAvailable(pgBigmOperatorClass),
}

// Migrations 454 and 455 restore the mutually exclusive comment search index
// selected before its retirement: pg_bigm deployments get the preferred bigram
// index, while pg_bigm-less self-hosted deployments get the trigram fallback.
// Migration 463 independently restores the optional issue-description bigram;
// migration 464's portable trigram rollback is unconditional.
var downMigrationConditions = map[string]migrationCondition{
	"454_drop_comment_content_bigm_index":   whenOperatorClassAvailable(pgBigmOperatorClass),
	"455_drop_comment_content_trgm_index":   whenOperatorClassUnavailable(pgBigmOperatorClass),
	"463_drop_issue_description_bigm_index": whenOperatorClassAvailable(pgBigmOperatorClass),
}

func hooksForDirection(direction string) map[string]preMigrationHook {
	switch direction {
	case "up":
		return preMigrationHooks
	case "down":
		return preRollbackHooks
	default:
		return nil
	}
}

func ensureSourceContextRollbackSafe(ctx context.Context, pool *pgxpool.Pool) error {
	var dataExists bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM issue_source_context)
		    OR EXISTS (SELECT 1 FROM attachment WHERE source_context_id IS NOT NULL)
		    OR EXISTS (SELECT 1 FROM issue_source_context_object_intent)
	`).Scan(&dataExists); err != nil {
		return fmt.Errorf("inspect source-context rollback ownership: %w", err)
	}
	if dataExists {
		return errors.New("cannot roll back issue source context while captured data or stored objects still exist; remove source-context captures and their stored objects through application cleanup, then retry")
	}
	return nil
}

func conditionsForDirection(direction string) map[string]migrationCondition {
	switch direction {
	case "up":
		return upMigrationConditions
	case "down":
		return downMigrationConditions
	default:
		return nil
	}
}

func skipMigration(reason string) migrationCondition {
	return func(context.Context, *pgxpool.Conn) (bool, string, error) {
		return false, reason, nil
	}
}

func whenIndexUsable(requirement usableIndexRequirement) migrationCondition {
	return func(ctx context.Context, conn *pgxpool.Conn) (bool, string, error) {
		usable, err := indexIsUsable(ctx, conn, requirement)
		if err != nil {
			return false, "", err
		}
		if !usable {
			return false, fmt.Sprintf("preferred index %s is unavailable or unusable", requirement.IndexRegclass), nil
		}
		return true, "", nil
	}
}

func whenIndexNotUsable(requirement usableIndexRequirement) migrationCondition {
	return func(ctx context.Context, conn *pgxpool.Conn) (bool, string, error) {
		usable, err := indexIsUsable(ctx, conn, requirement)
		if err != nil {
			return false, "", err
		}
		if usable {
			return false, fmt.Sprintf("preferred index %s is ready", requirement.IndexRegclass), nil
		}
		return true, "", nil
	}
}

// whenOperatorClassAvailable lets a migration's SQL run only where the operator
// class it names is installed, owned by the expected extension, and visible on
// the search_path the migration itself will resolve the unqualified name
// against — the condition runs on the same pinned connection as the SQL.
//
// Checking the extension alone would be weaker: an opclass in a schema outside
// the search_path still fails the CREATE INDEX, which would abort the run.
func whenOperatorClassAvailable(opclass extensionOperatorClass) migrationCondition {
	return func(ctx context.Context, conn *pgxpool.Conn) (bool, string, error) {
		var available bool
		if err := conn.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM pg_opclass opc
				JOIN pg_am am ON am.oid = opc.opcmethod
				JOIN pg_depend dep
				  ON dep.classid = 'pg_opclass'::regclass
				 AND dep.objid = opc.oid
				 AND dep.refclassid = 'pg_extension'::regclass
				 AND dep.deptype = 'e'
				JOIN pg_extension ext ON ext.oid = dep.refobjid
				WHERE opc.opcname = $1
				  AND am.amname = $2
				  AND ext.extname = $3
				  AND pg_opclass_is_visible(opc.oid)
			)
		`, opclass.OperatorClass, opclass.AccessMethod, opclass.Extension).Scan(&available); err != nil {
			return false, "", fmt.Errorf("inspect operator class %q: %w", opclass.OperatorClass, err)
		}
		if !available {
			return false, fmt.Sprintf("operator class %s (%s) is not installed", opclass.OperatorClass, opclass.Extension), nil
		}
		return true, "", nil
	}
}

func whenOperatorClassUnavailable(opclass extensionOperatorClass) migrationCondition {
	availableCondition := whenOperatorClassAvailable(opclass)
	return func(ctx context.Context, conn *pgxpool.Conn) (bool, string, error) {
		available, _, err := availableCondition(ctx, conn)
		if err != nil {
			return false, "", err
		}
		if available {
			return false, fmt.Sprintf("operator class %s (%s) is installed", opclass.OperatorClass, opclass.Extension), nil
		}
		return true, "", nil
	}
}

// indexIsUsable fails closed: every property needed by the search query must
// match before a fallback index may be skipped or removed. In particular, the
// preferred relation must be a live, ready, valid, non-partial GIN expression
// index owned by the expected extension. A same-named stale or drifted index is
// treated as unusable, preserving the fallback.
func indexIsUsable(ctx context.Context, conn *pgxpool.Conn, requirement usableIndexRequirement) (bool, error) {
	var usable bool
	err := conn.QueryRow(ctx, `
		SELECT COALESCE(
			idx.relkind = 'i'
			AND i.indisvalid
			AND i.indisready
			AND i.indislive
			AND NOT i.indisunique
			AND i.indpred IS NULL
			AND i.indexprs IS NOT NULL
			AND i.indrelid = to_regclass($2)
			AND i.indnkeyatts = 1
			AND i.indnatts = 1
			AND am.amname = $3
			AND opc.opcname = $4
			AND pg_get_indexdef(i.indexrelid, 1, FALSE) = $5
			AND EXISTS (
				SELECT 1
				FROM pg_depend dep
				JOIN pg_extension ext ON ext.oid = dep.refobjid
				WHERE dep.classid = 'pg_opclass'::regclass
				  AND dep.objid = opc.oid
				  AND dep.refclassid = 'pg_extension'::regclass
				  AND dep.deptype = 'e'
				  AND ext.extname = $6
			),
			FALSE
		)
		FROM pg_class idx
		LEFT JOIN pg_index i ON i.indexrelid = idx.oid
		LEFT JOIN pg_am am ON am.oid = idx.relam
		-- pg_index.indclass is an int2vector, whose subscripts start at zero.
		LEFT JOIN pg_opclass opc ON opc.oid = i.indclass[0]
		WHERE idx.oid = to_regclass($1)
	`,
		requirement.IndexRegclass,
		requirement.TableRegclass,
		requirement.AccessMethod,
		requirement.OperatorClass,
		requirement.Expression,
		requirement.Extension,
	).Scan(&usable)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect preferred index %q: %w", requirement.IndexRegclass, err)
	}
	return usable, nil
}

// cleanupInvalidConcurrentIndexHook removes an INVALID index left by an
// interrupted or failed CREATE INDEX CONCURRENTLY before the migration retries.
// Without this guard, CREATE INDEX ... IF NOT EXISTS would treat the leftover
// relation as success and allow a later migration to drop the still-valid old
// index. Non-index relations fail closed instead of being dropped implicitly.
func cleanupInvalidConcurrentIndexHook(indexRegclass string) preMigrationHook {
	return func(ctx context.Context, pool *pgxpool.Pool) error {
		var schemaName, relationName string
		var isIndex, isValid bool
		err := pool.QueryRow(ctx, `
			SELECT n.nspname, c.relname, c.relkind = 'i', COALESCE(i.indisvalid, FALSE)
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			LEFT JOIN pg_index i ON i.indexrelid = c.oid
			WHERE c.oid = to_regclass($1)
		`, indexRegclass).Scan(&schemaName, &relationName, &isIndex, &isValid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("inspect concurrent index %q: %w", indexRegclass, err)
		}
		if !isIndex {
			return fmt.Errorf("relation %q exists but is not an index", indexRegclass)
		}
		if isValid {
			return nil
		}

		qualifiedName := pgx.Identifier{schemaName, relationName}.Sanitize()
		if err := execConcurrentIndexDDL(ctx, pool, "DROP INDEX CONCURRENTLY IF EXISTS "+qualifiedName); err != nil {
			return fmt.Errorf("drop invalid concurrent index %s: %w", qualifiedName, err)
		}
		slog.Warn("removed invalid index before migration retry", "index", qualifiedName)
		return nil
	}
}

const concurrentIndexTimeoutRestoreTimeout = 5 * time.Second

var concurrentIndexDDLPattern = regexp.MustCompile(`(?i)\b(?:CREATE\s+(?:UNIQUE\s+)?|DROP\s+)INDEX\s+CONCURRENTLY\b`)

// isConcurrentIndexMigration reports whether sql contains a top-level
// CREATE [UNIQUE] INDEX CONCURRENTLY or DROP INDEX CONCURRENTLY statement.
// Comments, quoted strings, and quoted identifiers are stripped first so prose
// mentioning CONCURRENTLY never disables timeouts on ordinary migrations.
func isConcurrentIndexMigration(sql string) bool {
	return concurrentIndexDDLPattern.MatchString(stripSQLCommentsAndLiterals(sql))
}

func stripSQLCommentsAndLiterals(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))

	for i := 0; i < len(sql); {
		if sql[i] == '-' && i+1 < len(sql) && sql[i+1] == '-' {
			i += 2
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
			continue
		}

		if sql[i] == '/' && i+1 < len(sql) && sql[i+1] == '*' {
			depth := 1
			i += 2
			for i < len(sql) && depth > 0 {
				if sql[i] == '/' && i+1 < len(sql) && sql[i+1] == '*' {
					depth++
					i += 2
				} else if sql[i] == '*' && i+1 < len(sql) && sql[i+1] == '/' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			b.WriteByte(' ')
			continue
		}

		if sql[i] == '\'' {
			isEscapeString := i > 0 && (sql[i-1] == 'e' || sql[i-1] == 'E') &&
				(i == 1 || !isSQLIdentChar(sql[i-2]))
			i++
			for i < len(sql) {
				if isEscapeString && sql[i] == '\\' && i+1 < len(sql) {
					i += 2
					continue
				}
				if sql[i] == '\'' {
					i++
					if i < len(sql) && sql[i] == '\'' {
						i++
						continue
					}
					break
				}
				i++
			}
			b.WriteByte(' ')
			continue
		}

		if sql[i] == '"' {
			i++
			for i < len(sql) {
				if sql[i] == '"' {
					i++
					if i < len(sql) && sql[i] == '"' {
						i++
						continue
					}
					break
				}
				i++
			}
			b.WriteByte(' ')
			continue
		}

		if sql[i] == '$' {
			if tag, ok := matchDollarQuoteTag(sql[i:]); ok {
				i += len(tag)
				if end := strings.Index(sql[i:], tag); end >= 0 {
					i += end + len(tag)
				} else {
					i = len(sql)
				}
				b.WriteByte(' ')
				continue
			}
		}

		b.WriteByte(sql[i])
		i++
	}

	return b.String()
}

func isSQLIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$'
}

func matchDollarQuoteTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	if s[1] == '$' {
		return "$$", true
	}
	if !((s[1] >= 'a' && s[1] <= 'z') || (s[1] >= 'A' && s[1] <= 'Z') || s[1] == '_') {
		return "", false
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		if c == '$' {
			return s[:i+1], true
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return "", false
		}
	}
	return "", false
}

// execConcurrentIndexDDL executes a CONCURRENTLY index DDL statement on a
// single pinned connection with lock_timeout and statement_timeout disabled
// for the duration of the statement, then restores the connection's prior
// timeouts before releasing it back to the pool.
func execConcurrentIndexDDL(ctx context.Context, pool *pgxpool.Pool, sql string) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection for concurrent index DDL: %w", err)
	}
	hijacked := false
	defer func() {
		if !hijacked {
			conn.Release()
		}
	}()

	hijacked, err = execConcurrentIndexDDLOnConn(ctx, conn, sql)
	return err
}

func execConcurrentIndexDDLOnConn(ctx context.Context, conn *pgxpool.Conn, sql string) (bool, error) {
	return withUnboundedConcurrentIndexTimeouts(ctx, conn, func(ctx context.Context, conn *pgxpool.Conn) error {
		_, err := conn.Exec(ctx, sql)
		return err
	})
}

// withUnboundedConcurrentIndexTimeouts temporarily disables session-level
// lock_timeout and statement_timeout on a pinned connection while fn runs,
// then restores the prior values with a fresh bounded background context.
//
// CONCURRENTLY index DDL cannot run inside a transaction block, so SET LOCAL
// is unavailable and session-level SET must execute on the exact same pinned
// connection as the DDL. If restoring either timeout fails (for example, after
// a server disconnect or broken session), conn is hijacked and closed instead
// of returning a connection with unbounded timeouts to the pool; hijacked is
// returned as true so the caller skips conn.Release().
func withUnboundedConcurrentIndexTimeouts(
	ctx context.Context,
	conn *pgxpool.Conn,
	fn func(context.Context, *pgxpool.Conn) error,
) (hijacked bool, err error) {
	var prevLockTimeout, prevStatementTimeout string
	if readErr := conn.QueryRow(ctx, "SHOW lock_timeout").Scan(&prevLockTimeout); readErr != nil {
		return false, fmt.Errorf("read session lock_timeout: %w", readErr)
	}
	if readErr := conn.QueryRow(ctx, "SHOW statement_timeout").Scan(&prevStatementTimeout); readErr != nil {
		return false, fmt.Errorf("read session statement_timeout: %w", readErr)
	}

	var lockTimeoutChanged, statementTimeoutChanged bool
	defer func() {
		if !lockTimeoutChanged && !statementTimeoutChanged {
			return
		}
		restoreCtx, cancel := context.WithTimeout(context.Background(), concurrentIndexTimeoutRestoreTimeout)
		defer cancel()

		var restoreErr error
		if lockTimeoutChanged {
			if _, rErr := conn.Exec(restoreCtx, "SELECT set_config('lock_timeout', $1, false)", prevLockTimeout); rErr != nil {
				restoreErr = fmt.Errorf("restore session lock_timeout to %q: %w", prevLockTimeout, rErr)
			}
		}
		if restoreErr == nil && statementTimeoutChanged {
			if _, rErr := conn.Exec(restoreCtx, "SELECT set_config('statement_timeout', $1, false)", prevStatementTimeout); rErr != nil {
				restoreErr = fmt.Errorf("restore session statement_timeout to %q: %w", prevStatementTimeout, rErr)
			}
		}
		if restoreErr != nil {
			hijacked = true
			if closeErr := conn.Hijack().Close(restoreCtx); closeErr != nil {
				restoreErr = errors.Join(restoreErr, fmt.Errorf("close dirty connection after timeout restore failure: %w", closeErr))
			}
			slog.Warn("failed to restore session timeouts after concurrent index DDL; closed connection", "error", restoreErr)
			if err == nil {
				err = restoreErr
			} else {
				err = errors.Join(err, restoreErr)
			}
		}
	}()

	if prevStatementTimeout != "0" {
		if _, setErr := conn.Exec(ctx, "SET statement_timeout = '0'"); setErr != nil {
			return false, fmt.Errorf("disable session statement_timeout: %w", setErr)
		}
		statementTimeoutChanged = true
	}
	if prevLockTimeout != "0" {
		if _, setErr := conn.Exec(ctx, "SET lock_timeout = '0'"); setErr != nil {
			return false, fmt.Errorf("disable session lock_timeout: %w", setErr)
		}
		lockTimeoutChanged = true
	}

	return false, fn(ctx, conn)
}

func runTaskUsageHourlyHook(ctx context.Context, pool *pgxpool.Pool) error {
	res, err := taskusagebackfill.Hook(ctx, pool, taskusagebackfill.HookOptions{})
	if err != nil {
		return fmt.Errorf("task_usage_hourly pre-103 hook: %w", err)
	}
	if res.Skipped != "" {
		slog.Info("task_usage hourly rollup hook: skipped",
			"reason", res.Skipped,
			"watermark_stamped", res.WatermarkStamped)
		return nil
	}
	slog.Info("task_usage hourly rollup hook: backfill complete",
		"slices", res.SlicesProcessed,
		"rows_touched", res.RowsTouched,
		"from", res.From.Format("2006-01-02T15:04:05Z07:00"),
		"to", res.To.Format("2006-01-02T15:04:05Z07:00"))
	return nil
}

// runAttributionStrictHook backfills accountable_user_id from
// originator_user_id before migration 198 validates the strict attribution
// constraint, so self-hosted upgrades that never ran the out-of-band
// backfill recover automatically (GH #5544 / MUL-4897).
func runAttributionStrictHook(ctx context.Context, pool *pgxpool.Pool) error {
	res, err := attributionbackfill.Hook(ctx, pool, attributionbackfill.HookOptions{})
	if err != nil {
		return fmt.Errorf("attribution strict-constraint pre-198 hook: %w", err)
	}
	slog.Info("attribution backfill hook: complete",
		"rows_backfilled", res.RowsBackfilled,
		"batches", res.Batches,
		"mismatch_normalized", res.MismatchNormalized)
	return nil
}

// migrationAdvisoryLockKey is the int64 identifier used with Postgres
// pg_advisory_lock to serialize the migration loop across concurrent
// runners (multi-replica backend Deployment, scale-up, or a manual
// `migrate up` overlapping with pod startup). The exact value is
// arbitrary — it just needs to be stable across every process that runs
// migrations against the same database. See GitHub multica-ai/multica#3647.
const migrationAdvisoryLockKey int64 = 7244554146635925501

// defaultSchemaMigrationsTable is the unqualified name of the bookkeeping
// table that tracks which migrations have been applied. Tests override
// this so a concurrent-race harness can run against the same shared
// Postgres without colliding with the production table.
const defaultSchemaMigrationsTable = "schema_migrations"

// runOptions carries everything runMigrations needs that is not the
// pool itself. Tests use it to inject a hermetic migrations directory,
// a unique per-test bookkeeping table, and a unique advisory-lock key
// that doesn't collide with any other migration runner sharing the same
// Postgres instance.
type runOptions struct {
	// Direction is "up" or "down".
	Direction string
	// Files is the ordered list of .sql files to apply. Production callers
	// pass migrations.Files(direction); tests pass a curated set written
	// to a t.TempDir().
	Files []string
	// SchemaMigrationsTable is the bookkeeping table to read/write.
	// May be schema-qualified (e.g. "migrate_test_xyz.schema_migrations").
	// Empty means defaultSchemaMigrationsTable.
	SchemaMigrationsTable string
	// AdvisoryLockKey is the int64 used with pg_advisory_lock. Zero means
	// migrationAdvisoryLockKey. Tests pass a unique key per run so
	// concurrent test workers do not block on the production migration
	// runner if it happens to share the database.
	AdvisoryLockKey int64
	// Hooks maps migration version → pre-migration hook. The hook
	// receives the pool (not the loop's pinned conn) so it can take
	// its own session-level locks. nil or missing entries mean "no
	// hook" and the migration runs straight through. Production main()
	// passes the direction-specific hook map; tests leave this nil unless they
	// exercise a hook.
	Hooks map[string]preMigrationHook
	// Conditions maps migration version → a read-only gate that decides
	// whether the SQL file should execute. A false result still advances the
	// migration ledger, allowing later migrations to run in environments where
	// this version's DDL is intentionally unnecessary.
	Conditions map[string]migrationCondition
}

func main() {
	logger.Init()

	if len(os.Args) < 2 {
		fmt.Println("Usage: go run ./cmd/migrate <up|down>")
		os.Exit(1)
	}

	direction := os.Args[1]
	if direction != "up" && direction != "down" {
		fmt.Println("Usage: go run ./cmd/migrate <up|down>")
		os.Exit(1)
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}

	startupSettings := dbstartup.SettingsFromEnv()
	poolConfig, err := dbstartup.ParsePoolConfig(dbURL, startupSettings.ConnectTimeout)
	if err != nil {
		slog.Error("unable to connect to database", "error", err)
		os.Exit(1)
	}
	poolConfig.ConnConfig.OnNotice = logMigrationNotice
	pool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		slog.Error("unable to connect to database", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	files, err := migrations.Files(direction)
	if err != nil {
		slog.Error("failed to find migration files", "error", err)
		os.Exit(1)
	}

	options := runOptions{
		Direction:  direction,
		Files:      files,
		Hooks:      hooksForDirection(direction),
		Conditions: conditionsForDirection(direction),
	}
	startupCtx, stopStartup := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopStartup()
	retryOptions := startupSettings.RetryOptions()
	retryOptions.ShouldRetry = dbstartup.IsTransientDatabaseError
	retryOptions.OnRetry = func(event dbstartup.RetryEvent) {
		slog.Warn("database unavailable before migrations; retrying",
			"attempt", event.Attempt,
			"retry_in", event.Delay,
			"error", event.Err,
		)
	}
	if err := dbstartup.Retry(startupCtx, retryOptions, pool.Ping); err != nil {
		slog.Error("unable to ping database", "error", err)
		os.Exit(1)
	}

	migrationErr := runMigrations(startupCtx, pool, options)
	if migrationErr != nil && startupSettings.StartupTimeout > 0 && dbstartup.IsTransientDatabaseError(migrationErr) {
		slog.Warn("migration interrupted by database unavailability; retrying", "error", migrationErr)
		migrationRetryOptions := startupSettings.RetryOptions()
		migrationRetryOptions.ShouldRetry = dbstartup.IsTransientDatabaseError
		migrationRetryOptions.AllowOperationPastTimeout = true
		migrationRetryOptions.OnRetry = func(event dbstartup.RetryEvent) {
			slog.Warn("database unavailable during migration retry",
				"attempt", event.Attempt,
				"retry_in", event.Delay,
				"error", event.Err,
			)
		}
		migrationErr = dbstartup.Retry(startupCtx, migrationRetryOptions, func(attemptCtx context.Context) error {
			if err := pool.Ping(attemptCtx); err != nil {
				return fmt.Errorf("ping database: %w", err)
			}
			return runMigrations(attemptCtx, pool, options)
		})
	}
	if migrationErr != nil {
		slog.Error("migration run failed", "error", migrationErr)
		os.Exit(1)
	}

	fmt.Println("Done.")
}

// migrationReportPrefix marks a notice a migration raises on purpose to say
// what it changed, e.g.
//
//	RAISE NOTICE 'migration report: renamed % row(s)', n;
//
// Only these reach the migration log. The server's own notices cannot be told
// apart from a deliberate RAISE by condition code — "does not exist, skipping"
// and the rename notice of ADD CONSTRAINT ... USING INDEX both carry SQLSTATE
// 00000 — so the marker is explicit.
const migrationReportPrefix = "migration report: "

// migrationReport returns the text of a notice raised with
// migrationReportPrefix, and false for every other notice.
func migrationReport(notice *pgconn.Notice) (string, bool) {
	return strings.CutPrefix(notice.Message, migrationReportPrefix)
}

// logMigrationNotice forwards migration reports to the migration log. pgx
// drops server notices unless a handler is set, so without it the per-row
// report a data-repair migration prints (e.g. 476) never reached whoever ran
// the deploy.
func logMigrationNotice(_ *pgconn.PgConn, notice *pgconn.Notice) {
	if report, ok := migrationReport(notice); ok {
		slog.Info("migration report", "message", report)
	}
}

// runMigrations applies (direction="up") or rolls back (direction="down")
// the given file list against the supplied pool, serialized through a
// Postgres session-level advisory lock so multiple concurrent runners
// (multi-replica startup, scale-up, manual migrate overlap) take turns
// instead of racing each other.
//
// It is safe to invoke concurrently from multiple goroutines or
// processes against the same database with the same options: every
// caller blocks on pg_advisory_lock, and once it is their turn the
// already-applied EXISTS check turns each finished migration into a
// no-op skip. See GitHub multica-ai/multica#3647 / MUL-2923.
func runMigrations(ctx context.Context, pool *pgxpool.Pool, opts runOptions) error {
	switch opts.Direction {
	case "up", "down":
		// ok
	default:
		return fmt.Errorf("invalid direction %q (want \"up\" or \"down\")", opts.Direction)
	}

	table := opts.SchemaMigrationsTable
	if table == "" {
		table = defaultSchemaMigrationsTable
	}
	tableIdent, err := quoteQualifiedIdentifier(table)
	if err != nil {
		return fmt.Errorf("invalid schema migrations table %q: %w", table, err)
	}
	lockKey := opts.AdvisoryLockKey
	if lockKey == 0 {
		lockKey = migrationAdvisoryLockKey
	}

	// pg_advisory_lock is scoped to a single session, so we must pin one
	// *pgxpool.Conn for the whole run — calling pool.Exec would attach the
	// lock to a random connection that pgxpool could hand back out before
	// the loop finishes, making the lock effectively a no-op. We use the
	// blocking pg_advisory_lock (not pg_try_*) so a late-arriving runner
	// queues behind the current one instead of crash-looping; once it
	// acquires the lock the EXISTS checks below turn finished migrations
	// into no-op skips.
	//
	// We deliberately do NOT wrap the loop in a single transaction: the
	// repo already ships migrations using CREATE INDEX CONCURRENTLY,
	// which Postgres rejects inside a transaction block.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	connHijacked := false
	defer func() {
		if !connHijacked {
			conn.Release()
		}
	}()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		return fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	// Best-effort explicit unlock on the success path. On error returns
	// the defer still runs; on os.Exit error paths in main() it does not,
	// but session-level advisory locks are released automatically when
	// the connection closes at process exit, so the next runner is never
	// permanently blocked. If conn was hijacked and closed after a failed
	// timeout restore, closing the connection already released the lock.
	defer func() {
		if connHijacked {
			return
		}
		if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
			slog.Warn("failed to release migration advisory lock", "error", err)
		}
	}()

	// Create migrations tracking table.
	if _, err := conn.Exec(ctx, fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS %s (
			version TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`, tableIdent)); err != nil {
		return fmt.Errorf("create migrations table: %w", err)
	}

	existsSQL := fmt.Sprintf("SELECT EXISTS(SELECT 1 FROM %s WHERE version = $1)", tableIdent)
	insertSQL := fmt.Sprintf("INSERT INTO %s (version) VALUES ($1)", tableIdent)
	deleteSQL := fmt.Sprintf("DELETE FROM %s WHERE version = $1", tableIdent)

	for _, file := range opts.Files {
		version := migrations.ExtractVersion(file)

		var exists bool
		if err := conn.QueryRow(ctx, existsSQL, version).Scan(&exists); err != nil {
			return fmt.Errorf("check migration %q: %w", version, err)
		}

		if opts.Direction == "up" {
			if exists {
				fmt.Printf("  skip  %s (already applied)\n", version)
				continue
			}
		} else {
			if !exists {
				fmt.Printf("  skip  %s (not applied)\n", version)
				continue
			}
		}

		sql, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read migration %q: %w", file, err)
		}

		// Run any pre-migration hook before the SQL file. Hooks
		// receive the *pgxpool.Pool (not the loop's pinned conn), so
		// they can acquire other session-level locks without
		// colliding with migrationAdvisoryLockKey. Hook failures
		// abort the run before schema_migrations is updated, so the
		// same version retries cleanly on the next invocation.
		if hook, ok := opts.Hooks[version]; ok && hook != nil {
			slog.Info("running pre-migration hook", "version", version, "direction", opts.Direction)
			if err := hook(ctx, pool); err != nil {
				return fmt.Errorf("pre-migration hook for %q (%s): %w", version, opts.Direction, err)
			}
		}

		applySQL := true
		conditionReason := ""
		if condition, ok := opts.Conditions[version]; ok && condition != nil {
			applySQL, conditionReason, err = condition(ctx, conn)
			if err != nil {
				return fmt.Errorf("evaluate migration condition for %q (%s): %w", version, opts.Direction, err)
			}
		}

		if applySQL {
			sqlText := string(sql)
			if isConcurrentIndexMigration(sqlText) {
				var hijacked bool
				hijacked, err = execConcurrentIndexDDLOnConn(ctx, conn, sqlText)
				if hijacked {
					connHijacked = true
				}
			} else {
				_, err = conn.Exec(ctx, sqlText)
			}
			if err != nil {
				return fmt.Errorf("apply migration %q: %w", file, err)
			}
		}

		if opts.Direction == "up" {
			_, err = conn.Exec(ctx, insertSQL, version)
		} else {
			_, err = conn.Exec(ctx, deleteSQL, version)
		}
		if err != nil {
			return fmt.Errorf("record migration %q: %w", version, err)
		}

		if applySQL {
			fmt.Printf("  %s  %s\n", opts.Direction, version)
		} else {
			fmt.Printf("  %s  %s (SQL skipped: %s)\n", opts.Direction, version, conditionReason)
		}
	}

	return nil
}

// quoteQualifiedIdentifier safely quotes either an unqualified table
// name ("foo") or a schema-qualified name ("schema.foo") for embedding
// into a SQL statement. Postgres does not let parametrized queries
// supply identifiers, so we have to interpolate, but pgx.Identifier
// does the right escaping (double-quotes, embedded-quote handling).
//
// The accepted shape is exactly one or two dot-separated components.
// Names containing more than one dot are rejected outright rather than
// silently sanitized into a "schema"."b.c" reference, which is valid
// SQL but almost certainly not what the caller meant.
func quoteQualifiedIdentifier(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("empty identifier")
	}
	parts := strings.Split(name, ".")
	if len(parts) > 2 {
		return "", fmt.Errorf("identifier %q has more than one dot; only schema.table is supported", name)
	}
	for _, p := range parts {
		if p == "" {
			return "", fmt.Errorf("empty component in %q", name)
		}
	}
	return pgx.Identifier(parts).Sanitize(), nil
}
