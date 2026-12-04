CREATE TABLE _native_setting(name TEXT PRIMARY KEY, value TEXT) STRICT;

CREATE TABLE _native_transaction(id INTEGER PRIMARY KEY CHECK(id=1), sequence INTEGER NOT NULL) STRICT; INSERT INTO _native_transaction VALUES(1,0);

CREATE TABLE _native_schema(version INTEGER PRIMARY KEY, checksum TEXT NOT NULL) STRICT;

CREATE TABLE _native_function(name TEXT PRIMARY KEY, definition TEXT NOT NULL) STRICT;

CREATE TABLE "activity_log" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT,
  "actor_type" TEXT,
  "actor_id" TEXT,
  "action" TEXT NOT NULL,
  "details" TEXT NOT NULL DEFAULT ('{}'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "activity_log_actor_type_check" CHECK (((actor_type IN ('member', 'agent', 'system')))),
  CONSTRAINT "activity_log_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "agent" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "avatar_url" TEXT,
  "runtime_mode" TEXT NOT NULL,
  "runtime_config" TEXT NOT NULL DEFAULT ('{}'),
  "visibility" TEXT NOT NULL DEFAULT ('private'),
  "status" TEXT NOT NULL DEFAULT ('offline'),
  "max_concurrent_tasks" INTEGER NOT NULL DEFAULT (6),
  "owner_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "description" TEXT NOT NULL DEFAULT (''),
  "runtime_id" TEXT,
  "instructions" TEXT NOT NULL DEFAULT (''),
  "archived_at" TEXT,
  "archived_by" TEXT,
  "custom_env" TEXT NOT NULL DEFAULT ('{}'),
  "custom_args" TEXT NOT NULL DEFAULT ('[]'),
  "mcp_config" TEXT,
  "model" TEXT,
  "thinking_level" TEXT,
  "composio_toolkit_allowlist" TEXT,
  "permission_mode" TEXT NOT NULL DEFAULT ('private'),
  "kind" TEXT NOT NULL DEFAULT ('user'),
  "system_key" TEXT,
  "disabled_runtime_skills" TEXT NOT NULL DEFAULT ('[]'),
  "service_tier" TEXT,
  "conversation_starters" TEXT NOT NULL DEFAULT ('[]'),
  "custom_env_sealed" BLOB,
  "custom_args_sealed" BLOB,
  "mcp_config_sealed" BLOB,
  "tool_details_visibility" TEXT NOT NULL DEFAULT ('everyone'),
  CONSTRAINT "agent_conversation_starters_check" CHECK ((((NATIVE_JSON_TYPEOF(conversation_starters) = 'array') AND (JSON_ARRAY_LENGTH(conversation_starters) <= 3)))),
  CONSTRAINT "agent_description_length" CHECK (((LENGTH(description) <= 255))),
  CONSTRAINT "agent_kind_check" CHECK (((kind IN ('user', 'system')))),
  CONSTRAINT "agent_permission_mode_check" CHECK (((permission_mode IN ('private', 'public_to')))),
  CONSTRAINT "agent_pkey" PRIMARY KEY (id),
  CONSTRAINT "agent_runtime_mode_check" CHECK (((runtime_mode IN ('local', 'cloud')))),
  CONSTRAINT "agent_status_check" CHECK (((status IN ('idle', 'working', 'blocked', 'error', 'offline')))),
  CONSTRAINT "agent_visibility_check" CHECK (((visibility IN ('workspace', 'private')))),
  CONSTRAINT "agent_workspace_name_unique" UNIQUE (workspace_id, name)
) STRICT;

CREATE TABLE "agent_app" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "toolkit_slug" TEXT NOT NULL,
  "account_scope" TEXT NOT NULL,
  "level" TEXT NOT NULL DEFAULT ('confirm_writes'),
  "created_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "agent_app_account_scope_check" CHECK (((account_scope IN ('team', 'personal')))),
  CONSTRAINT "agent_app_level_check" CHECK (((level IN ('read', 'write', 'confirm_writes')))),
  CONSTRAINT "agent_app_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "agent_builder_draft" (
  "chat_session_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "draft" TEXT NOT NULL DEFAULT ('{}'),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "agent_builder_draft_pkey" PRIMARY KEY (chat_session_id)
) STRICT;

CREATE TABLE "agent_invocation_target" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "agent_id" TEXT NOT NULL,
  "target_type" TEXT NOT NULL,
  "target_id" TEXT NOT NULL,
  "created_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "agent_invocation_target_agent_id_target_type_target_id_key" UNIQUE (agent_id, target_type, target_id),
  CONSTRAINT "agent_invocation_target_pkey" PRIMARY KEY (id),
  CONSTRAINT "agent_invocation_target_target_type_check" CHECK (((target_type IN ('workspace', 'member', 'team'))))
) STRICT;

CREATE TABLE "agent_mcp_server" (
  "agent_id" TEXT NOT NULL,
  "server_id" TEXT NOT NULL,
  "enabled" INTEGER NOT NULL DEFAULT (TRUE),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "agent_mcp_server_pkey" PRIMARY KEY (agent_id, server_id)
) STRICT;

CREATE TABLE "agent_runtime" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "daemon_id" TEXT,
  "name" TEXT NOT NULL,
  "runtime_mode" TEXT NOT NULL,
  "provider" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('offline'),
  "device_info" TEXT NOT NULL DEFAULT (''),
  "metadata" TEXT NOT NULL DEFAULT ('{}'),
  "last_seen_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "owner_id" TEXT,
  "legacy_daemon_id" TEXT,
  "visibility" TEXT NOT NULL DEFAULT ('private'),
  "profile_id" TEXT,
  "custom_name" TEXT,
  "shared_with" TEXT NOT NULL DEFAULT ('[]'),
  "max_concurrent_tasks" INTEGER,
  CONSTRAINT "agent_runtime_pkey" PRIMARY KEY (id),
  CONSTRAINT "agent_runtime_runtime_mode_check" CHECK (((runtime_mode IN ('local', 'cloud')))),
  CONSTRAINT "agent_runtime_status_check" CHECK (((status IN ('online', 'offline')))),
  CONSTRAINT "agent_runtime_visibility_check" CHECK (((visibility IN ('private', 'public'))))
) STRICT;

CREATE TABLE "agent_skill" (
  "agent_id" TEXT NOT NULL,
  "skill_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "enabled" INTEGER NOT NULL DEFAULT (TRUE),
  CONSTRAINT "agent_skill_pkey" PRIMARY KEY (agent_id, skill_id)
) STRICT;

CREATE TABLE "agent_task_queue" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "agent_id" TEXT NOT NULL,
  "issue_id" TEXT,
  "status" TEXT NOT NULL DEFAULT ('queued'),
  "priority" INTEGER NOT NULL DEFAULT (0),
  "dispatched_at" TEXT,
  "started_at" TEXT,
  "completed_at" TEXT,
  "result" TEXT,
  "error" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "context" TEXT,
  "runtime_id" TEXT,
  "session_id" TEXT,
  "work_dir" TEXT,
  "trigger_comment_id" TEXT,
  "chat_session_id" TEXT,
  "autopilot_run_id" TEXT,
  "attempt" INTEGER NOT NULL DEFAULT (1),
  "max_attempts" INTEGER NOT NULL DEFAULT (2),
  "parent_task_id" TEXT,
  "failure_reason" TEXT,
  "trigger_summary" TEXT,
  "force_fresh_session" INTEGER NOT NULL DEFAULT (FALSE),
  "is_leader_task" INTEGER NOT NULL DEFAULT (FALSE),
  "wait_reason" TEXT,
  "initiator_user_id" TEXT,
  "handoff_note" TEXT,
  "prepare_lease_expires_at" TEXT,
  "squad_id" TEXT,
  "runtime_mcp_overlay" TEXT,
  "escalation_for_task_id" TEXT,
  "fire_at" TEXT,
  "originator_user_id" TEXT,
  "runtime_connected_apps" TEXT,
  "coalesced_comment_ids" TEXT NOT NULL DEFAULT ('[]'),
  "delivered_comment_ids" TEXT NOT NULL DEFAULT ('[]'),
  "chat_input_task_id" TEXT,
  "chat_finalize_deferred_at" TEXT,
  "originator_source" TEXT,
  "delegated_from_task_id" TEXT,
  "retry_of_task_id" TEXT,
  "rerun_of_task_id" TEXT,
  "rule_version_id" TEXT,
  "trigger_evidence_kind" TEXT,
  "trigger_evidence_ref_id" TEXT,
  "accountable_user_id" TEXT,
  "session_rollout_missing" INTEGER NOT NULL DEFAULT (FALSE),
  "retired_session_id" TEXT,
  "quick_actions_disabled" INTEGER NOT NULL DEFAULT (FALSE),
  "regenerate_quick_actions_for" TEXT,
  "branch_name" TEXT,
  "durable_work_dir" TEXT,
  "channel_context_revision" INTEGER,
  "comment_thread_id" TEXT,
  "cancelled_by_type" TEXT,
  "cancelled_by_id" TEXT,
  "cancelled_by_name" TEXT,
  "issue_snapshot" TEXT,
  "workflow_step" TEXT,
  "usage_squad_id" TEXT,
  "doc_id" TEXT,
  "doc_thread_id" TEXT,
  "doc_comment_id" TEXT,
  "transcript_purged_at" TEXT,
  "transcript_purged_by" TEXT,
  CONSTRAINT "agent_task_queue_accountable_matches_originator" CHECK ((((originator_user_id IS NULL) OR ((NOT accountable_user_id IS NULL) AND (accountable_user_id = originator_user_id))))),
  CONSTRAINT "agent_task_queue_active_requires_runtime" CHECK ((((NOT runtime_id IS NULL) OR (NOT completed_at IS NULL)))),
  CONSTRAINT "agent_task_queue_pkey" PRIMARY KEY (id),
  CONSTRAINT "agent_task_queue_status_check" CHECK (((status IN ('queued', 'dispatched', 'running', 'completed', 'failed', 'cancelled', 'waiting_local_directory', 'deferred'))))
) STRICT;

CREATE TABLE "agent_to_label" (
  "agent_id" TEXT NOT NULL,
  "label_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "agent_to_label_pkey" PRIMARY KEY (agent_id, label_id)
) STRICT;

CREATE TABLE "app_action_request" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "kind" TEXT NOT NULL DEFAULT ('action'),
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "task_id" TEXT,
  "agent_id" TEXT,
  "issue_id" TEXT,
  "chat_session_id" TEXT,
  "approver_user_id" TEXT NOT NULL,
  "account_scope" TEXT NOT NULL,
  "toolkit_slug" TEXT NOT NULL,
  "tool_slug" TEXT NOT NULL DEFAULT (''),
  "action_class" TEXT NOT NULL DEFAULT ('send'),
  "arguments" TEXT NOT NULL DEFAULT ('{}'),
  "summary" TEXT NOT NULL DEFAULT (''),
  "approved_arguments" TEXT,
  "result" TEXT,
  "error" TEXT,
  "reason" TEXT,
  "expires_at" TEXT NOT NULL,
  "reminded_at" TEXT,
  "decided_by" TEXT,
  "decided_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "app_action_request_account_scope_check" CHECK (((account_scope IN ('team', 'personal')))),
  CONSTRAINT "app_action_request_kind_check" CHECK (((kind IN ('action', 'connect')))),
  CONSTRAINT "app_action_request_pkey" PRIMARY KEY (id),
  CONSTRAINT "app_action_request_status_check" CHECK (((status IN ('pending', 'approved', 'rejected', 'expired', 'failed', 'cancelled'))))
) STRICT;

CREATE TABLE "app_action_rule" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "owner_user_id" TEXT,
  "toolkit_slug" TEXT NOT NULL,
  "action_class" TEXT NOT NULL,
  "policy" TEXT NOT NULL,
  "updated_by" TEXT,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "app_action_rule_action_class_check" CHECK (((action_class IN ('read', 'write', 'send', 'delete', 'share')))),
  CONSTRAINT "app_action_rule_pkey" PRIMARY KEY (id),
  CONSTRAINT "app_action_rule_policy_check" CHECK (((policy IN ('allow', 'confirm', 'block'))))
) STRICT;

CREATE TABLE "app_tool_call" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "task_id" TEXT,
  "agent_id" TEXT NOT NULL,
  "issue_id" TEXT,
  "chat_session_id" TEXT,
  "triggered_by" TEXT,
  "account_scope" TEXT NOT NULL,
  "account_owner_user_id" TEXT,
  "toolkit_slug" TEXT NOT NULL,
  "tool_slug" TEXT NOT NULL,
  "action_class" TEXT NOT NULL,
  "outcome" TEXT NOT NULL,
  "request_id" TEXT,
  "error" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "metered_period_start" TEXT,
  CONSTRAINT "app_tool_call_outcome_check" CHECK (((outcome IN ('ok', 'error', 'blocked', 'pending', 'approved', 'rejected', 'rate_limited', 'quota_exceeded')))),
  CONSTRAINT "app_tool_call_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "app_tool_call_quota_period" (
  "workspace_id" TEXT NOT NULL,
  "period_start" TEXT NOT NULL,
  "period_end" TEXT NOT NULL,
  "used_count" INTEGER NOT NULL DEFAULT (0),
  "rejection_notified_at" TEXT,
  "rejection_notified_limits" TEXT NOT NULL DEFAULT ('[]'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "app_tool_call_quota_period_check" CHECK (((period_start < period_end))),
  CONSTRAINT "app_tool_call_quota_period_used_count_check" CHECK (((used_count >= 0)))
) STRICT;

CREATE TABLE "app_tool_class_override" (
  "workspace_id" TEXT NOT NULL,
  "toolkit_slug" TEXT NOT NULL,
  "tool_slug" TEXT NOT NULL,
  "action_class" TEXT NOT NULL,
  "updated_by" TEXT,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "app_tool_class_override_action_class_check" CHECK (((action_class IN ('read', 'write', 'send', 'delete', 'share')))),
  CONSTRAINT "app_tool_class_override_pkey" PRIMARY KEY (workspace_id, toolkit_slug, tool_slug)
) STRICT;

CREATE TABLE "attachment" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT,
  "comment_id" TEXT,
  "uploader_type" TEXT NOT NULL,
  "uploader_id" TEXT NOT NULL,
  "filename" TEXT NOT NULL,
  "url" TEXT NOT NULL,
  "content_type" TEXT NOT NULL,
  "size_bytes" INTEGER NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "chat_session_id" TEXT,
  "chat_message_id" TEXT,
  "task_id" TEXT,
  "source_context_id" TEXT,
  "width" INTEGER,
  "height" INTEGER,
  CONSTRAINT "attachment_pkey" PRIMARY KEY (id),
  CONSTRAINT "attachment_uploader_type_check" CHECK (((uploader_type IN ('member', 'agent'))))
) STRICT;

CREATE TABLE "autopilot" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "title" TEXT NOT NULL,
  "description" TEXT,
  "assignee_id" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('active'),
  "execution_mode" TEXT NOT NULL DEFAULT ('create_issue'),
  "issue_title_template" TEXT,
  "created_by_type" TEXT NOT NULL,
  "created_by_id" TEXT NOT NULL,
  "last_run_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "assignee_type" TEXT NOT NULL DEFAULT ('agent'),
  "project_id" TEXT,
  "pause_reason" TEXT,
  CONSTRAINT "autopilot_assignee_type_check" CHECK (((assignee_type IN ('agent', 'squad')))),
  CONSTRAINT "autopilot_created_by_type_check" CHECK (((created_by_type IN ('member', 'agent')))),
  CONSTRAINT "autopilot_execution_mode_check" CHECK (((execution_mode IN ('create_issue', 'run_only')))),
  CONSTRAINT "autopilot_pkey" PRIMARY KEY (id),
  CONSTRAINT "autopilot_status_check" CHECK (((status IN ('active', 'paused', 'archived'))))
) STRICT;

CREATE TABLE "autopilot_collaborator" (
  "autopilot_id" TEXT NOT NULL,
  "user_type" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "granted_by" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "autopilot_collaborator_pkey" PRIMARY KEY (autopilot_id, user_type, user_id),
  CONSTRAINT "autopilot_collaborator_user_type_check" CHECK (((user_type = 'member')))
) STRICT;

CREATE TABLE "autopilot_quota_period" (
  "workspace_id" TEXT NOT NULL,
  "period_start" TEXT NOT NULL,
  "period_end" TEXT NOT NULL,
  "used_count" INTEGER NOT NULL DEFAULT (0),
  "reserved_count" INTEGER NOT NULL DEFAULT (0),
  "blocked_counts" TEXT NOT NULL DEFAULT ('{}'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "rejection_notified_at" TEXT,
  "rejection_notified_limit" INTEGER,
  CONSTRAINT "autopilot_quota_period_check" CHECK (((period_start < period_end))),
  CONSTRAINT "autopilot_quota_period_pkey" PRIMARY KEY (workspace_id, period_start, period_end),
  CONSTRAINT "autopilot_quota_period_reserved_count_check" CHECK (((reserved_count >= 0))),
  CONSTRAINT "autopilot_quota_period_used_count_check" CHECK (((used_count >= 0)))
) STRICT;

CREATE TABLE "autopilot_quota_reservation" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "period_start" TEXT NOT NULL,
  "period_end" TEXT NOT NULL,
  "policy_revision" INTEGER NOT NULL,
  "subscription_version" INTEGER NOT NULL,
  "source" TEXT NOT NULL,
  "idempotency_key" TEXT NOT NULL,
  "state" TEXT NOT NULL DEFAULT ('reserved'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "finalized_at" TEXT,
  CONSTRAINT "autopilot_quota_reservation_check" CHECK (((period_start < period_end))),
  CONSTRAINT "autopilot_quota_reservation_pkey" PRIMARY KEY (id),
  CONSTRAINT "autopilot_quota_reservation_state_check" CHECK (((state IN ('reserved', 'consumed', 'released'))))
) STRICT;

CREATE TABLE "autopilot_rule_version" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "autopilot_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "published_by_type" TEXT NOT NULL,
  "published_by_id" TEXT,
  "config_summary" TEXT NOT NULL DEFAULT ('{}'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "autopilot_rule_version_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "autopilot_run" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "autopilot_id" TEXT NOT NULL,
  "trigger_id" TEXT,
  "source" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "issue_id" TEXT,
  "task_id" TEXT,
  "triggered_at" TEXT NOT NULL DEFAULT (native_now()),
  "completed_at" TEXT,
  "failure_reason" TEXT,
  "trigger_payload" TEXT,
  "result" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "squad_id" TEXT,
  "planned_at" TEXT,
  "webhook_delivery_id" TEXT,
  "quota_reservation_id" TEXT,
  "reason_code" TEXT,
  "idempotency_key" TEXT,
  CONSTRAINT "autopilot_run_pkey" PRIMARY KEY (id),
  CONSTRAINT "autopilot_run_source_check" CHECK (((source IN ('schedule', 'manual', 'webhook', 'api')))),
  CONSTRAINT "autopilot_run_status_check" CHECK (((status IN ('issue_created', 'running', 'completed', 'failed', 'skipped'))))
) STRICT;

CREATE TABLE "autopilot_subscriber" (
  "autopilot_id" TEXT NOT NULL,
  "user_type" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "autopilot_subscriber_pkey" PRIMARY KEY (autopilot_id, user_type, user_id),
  CONSTRAINT "autopilot_subscriber_user_type_check" CHECK (((user_type = 'member')))
) STRICT;

CREATE TABLE "autopilot_trigger" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "autopilot_id" TEXT NOT NULL,
  "kind" TEXT NOT NULL,
  "enabled" INTEGER NOT NULL DEFAULT (TRUE),
  "cron_expression" TEXT,
  "timezone" TEXT DEFAULT ('UTC'),
  "next_run_at" TEXT,
  "webhook_token" TEXT,
  "label" TEXT,
  "last_fired_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "provider" TEXT NOT NULL DEFAULT ('generic'),
  "signing_secret" TEXT,
  "event_filters" TEXT,
  "published_by_type" TEXT,
  "published_by_id" TEXT,
  "created_by_type" TEXT,
  "created_by_id" TEXT,
  CONSTRAINT "autopilot_trigger_kind_check" CHECK (((kind IN ('schedule', 'webhook', 'api')))),
  CONSTRAINT "autopilot_trigger_pkey" PRIMARY KEY (id),
  CONSTRAINT "autopilot_trigger_provider_check" CHECK (((provider IN ('generic', 'github'))))
) STRICT;

CREATE TABLE "channel_binding_token" (
  "token_hash" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "channel_type" TEXT NOT NULL,
  "channel_user_id" TEXT NOT NULL,
  "expires_at" TEXT NOT NULL,
  "consumed_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "channel_binding_token_pkey" PRIMARY KEY (token_hash),
  CONSTRAINT "channel_binding_token_ttl_cap" CHECK (((expires_at <= (NATIVE_DATEADD(created_at, NATIVE_INTERVAL('00:15:00'))))))
) STRICT;

CREATE TABLE "channel_chat_context_generation" (
  "chat_session_id" TEXT NOT NULL,
  "revision" INTEGER NOT NULL,
  "history_start_message_id" TEXT,
  "history_end_message_id" TEXT,
  "history_boundary_pending" INTEGER NOT NULL DEFAULT (FALSE),
  "pending_fresh" INTEGER NOT NULL DEFAULT (FALSE),
  "initiator_user_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_message_id" TEXT,
  "last_thread_id" TEXT,
  "last_sender_id" TEXT
) STRICT;

CREATE TABLE "channel_chat_session_binding" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "chat_session_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "channel_type" TEXT NOT NULL,
  "channel_chat_id" TEXT NOT NULL,
  "chat_type" TEXT NOT NULL,
  "last_message_id" TEXT,
  "last_thread_id" TEXT,
  "config" TEXT NOT NULL DEFAULT ('{}'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "pending_fresh" INTEGER NOT NULL DEFAULT (FALSE),
  "context_revision" INTEGER NOT NULL DEFAULT (1),
  "route_revision" INTEGER NOT NULL DEFAULT (1),
  "retired_at" TEXT,
  "history_start_message_id" TEXT,
  "history_end_message_id" TEXT,
  "history_boundary_pending" INTEGER NOT NULL DEFAULT (FALSE),
  CONSTRAINT "channel_chat_session_binding_chat_session_id_key" UNIQUE (chat_session_id),
  CONSTRAINT "channel_chat_session_binding_chat_type_check" CHECK (((chat_type IN ('p2p', 'group')))),
  CONSTRAINT "channel_chat_session_binding_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "channel_inbound_audit" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "installation_id" TEXT,
  "channel_type" TEXT NOT NULL,
  "channel_chat_id" TEXT,
  "event_type" TEXT NOT NULL,
  "channel_event_id" TEXT,
  "channel_message_id" TEXT,
  "drop_reason" TEXT NOT NULL,
  "received_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "channel_inbound_audit_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "channel_inbound_message_dedup" (
  "installation_id" TEXT NOT NULL,
  "message_id" TEXT NOT NULL,
  "received_at" TEXT NOT NULL DEFAULT (native_now()),
  "processed_at" TEXT,
  "claim_token" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  CONSTRAINT "channel_inbound_message_dedup_pkey" PRIMARY KEY (installation_id, message_id)
) STRICT;

CREATE TABLE "channel_installation" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "channel_type" TEXT NOT NULL,
  "config" TEXT NOT NULL DEFAULT ('{}'),
  "status" TEXT NOT NULL DEFAULT ('active'),
  "ws_lease_token" TEXT,
  "ws_lease_expires_at" TEXT,
  "installer_user_id" TEXT NOT NULL,
  "installed_at" TEXT NOT NULL DEFAULT (native_now()),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "channel_installation_pkey" PRIMARY KEY (id),
  CONSTRAINT "channel_installation_status_check" CHECK (((status IN ('active', 'revoked')))),
  CONSTRAINT "channel_installation_workspace_id_agent_id_channel_type_key" UNIQUE (workspace_id, agent_id, channel_type)
) STRICT;

CREATE TABLE "channel_media_pending_object" (
  "storage_key" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "chat_message_id" TEXT NOT NULL,
  "storage_url" TEXT NOT NULL,
  "installation_id" TEXT,
  "state" TEXT NOT NULL DEFAULT ('pending'),
  "lease_token" TEXT,
  "lease_expires_at" TEXT,
  "attempt" INTEGER NOT NULL DEFAULT (0),
  "next_attempt_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_error" TEXT,
  "tombstone_pass" INTEGER NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "channel_media_pending_object_pkey" PRIMARY KEY (storage_key),
  CONSTRAINT "channel_media_pending_object_state_check" CHECK (((state IN ('pending', 'deleting', 'tombstoned'))))
) STRICT;

CREATE TABLE "channel_outbound_card_message" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "chat_session_id" TEXT NOT NULL,
  "task_id" TEXT,
  "channel_type" TEXT NOT NULL,
  "channel_chat_id" TEXT NOT NULL,
  "channel_card_message_id" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "last_patched_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "channel_outbound_card_message_pkey" PRIMARY KEY (id),
  CONSTRAINT "channel_outbound_card_message_status_check" CHECK (((status IN ('pending', 'streaming', 'final', 'error'))))
) STRICT;

CREATE TABLE "channel_outbound_message" (
  "installation_id" TEXT NOT NULL,
  "channel_type" TEXT NOT NULL,
  "channel_message_id" TEXT NOT NULL,
  "binding_id" TEXT NOT NULL,
  "route_revision" INTEGER NOT NULL,
  "task_id" TEXT,
  "outbound_kind" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now())
) STRICT;

CREATE TABLE "channel_reply_delivery" (
  "turn_id" TEXT NOT NULL,
  "task_id" TEXT NOT NULL,
  "binding_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "channel_type" TEXT NOT NULL,
  "chat_id" TEXT NOT NULL,
  "phase" TEXT NOT NULL,
  "send_state" TEXT NOT NULL,
  "message_id" TEXT NOT NULL DEFAULT (''),
  "chunks_sent" INTEGER NOT NULL DEFAULT (0),
  "owner_token" TEXT,
  "owner_expires_at" TEXT,
  "settled_reason" TEXT NOT NULL DEFAULT (''),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "attempt_depth" INTEGER NOT NULL DEFAULT (0),
  CONSTRAINT "channel_reply_delivery_attempt_depth_check" CHECK (((attempt_depth >= 0))),
  CONSTRAINT "channel_reply_delivery_chunks_sent_check" CHECK (((chunks_sent >= 0))),
  CONSTRAINT "channel_reply_delivery_phase_check" CHECK (((phase IN ('streaming', 'terminal', 'settled')))),
  CONSTRAINT "channel_reply_delivery_send_state_check" CHECK (((send_state IN ('none', 'in_flight', 'known', 'unknown'))))
) STRICT;

CREATE TABLE "channel_task_delivery" (
  "task_id" TEXT NOT NULL,
  "binding_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "channel_type" TEXT NOT NULL,
  "channel_chat_id" TEXT NOT NULL,
  "chat_type" TEXT NOT NULL,
  "channel_message_id" TEXT,
  "channel_thread_id" TEXT,
  "route_revision" INTEGER NOT NULL,
  "config" TEXT NOT NULL DEFAULT ('{}'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "channel_sender_id" TEXT,
  CONSTRAINT "channel_task_delivery_pkey" PRIMARY KEY (task_id)
) STRICT;

CREATE TABLE "channel_typing_reaction" (
  "id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "chat_session_id" TEXT NOT NULL,
  "chat_message_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "channel_message_id" TEXT NOT NULL,
  "installation_snapshot" TEXT NOT NULL,
  "reaction_id" TEXT NOT NULL DEFAULT (''),
  "add_finished" INTEGER NOT NULL DEFAULT (FALSE),
  "cleanup_required" INTEGER NOT NULL DEFAULT (FALSE),
  "cleaned_at" TEXT,
  "retry_after" TEXT NOT NULL DEFAULT (native_now()),
  "attempts" INTEGER NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "abandoned_at" TEXT,
  "quota_slot" INTEGER
) STRICT;

CREATE TABLE "channel_user_binding" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "multica_user_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "channel_type" TEXT NOT NULL,
  "channel_user_id" TEXT NOT NULL,
  "config" TEXT NOT NULL DEFAULT ('{}'),
  "bound_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "channel_user_binding_installation_id_channel_user_id_key" UNIQUE (installation_id, channel_user_id),
  CONSTRAINT "channel_user_binding_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "chat_draft_restore" (
  "id" TEXT NOT NULL,
  "chat_session_id" TEXT NOT NULL,
  "task_id" TEXT NOT NULL,
  "content" TEXT NOT NULL,
  "attachment_ids" TEXT NOT NULL DEFAULT ('[]'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "chat_draft_restore_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "chat_message" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "chat_session_id" TEXT NOT NULL,
  "role" TEXT NOT NULL,
  "content" TEXT NOT NULL,
  "task_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "failure_reason" TEXT,
  "elapsed_ms" INTEGER,
  "message_kind" TEXT NOT NULL DEFAULT ('message'),
  "channel_media_pending_until" TEXT,
  "channel_ingested" INTEGER NOT NULL DEFAULT (FALSE),
  "quick_actions" TEXT NOT NULL DEFAULT ('[]'),
  "channel_context_revision" INTEGER,
  "channel_outbound_type" TEXT,
  "channel_outbound_installation_id" TEXT,
  "channel_outbound_chat_id" TEXT,
  "channel_outbound_message_ids" TEXT,
  "channel_typing_settled" INTEGER NOT NULL DEFAULT (FALSE),
  "wakeup_id" TEXT,
  CONSTRAINT "chat_message_pkey" PRIMARY KEY (id),
  CONSTRAINT "chat_message_role_check" CHECK (((role IN ('user', 'assistant'))))
) STRICT;

CREATE TABLE "chat_pinned_agent" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "position" REAL NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "chat_pinned_agent_pkey" PRIMARY KEY (id),
  CONSTRAINT "chat_pinned_agent_workspace_id_user_id_agent_id_key" UNIQUE (workspace_id, user_id, agent_id)
) STRICT;

CREATE TABLE "chat_session" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "creator_id" TEXT NOT NULL,
  "title" TEXT NOT NULL DEFAULT (''),
  "session_id" TEXT,
  "work_dir" TEXT,
  "status" TEXT NOT NULL DEFAULT ('active'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "unread_since" TEXT,
  "runtime_id" TEXT,
  "last_read_at" TEXT NOT NULL DEFAULT (native_now()),
  "is_agent_intro" INTEGER NOT NULL DEFAULT (FALSE),
  "pinned_at" TEXT,
  "project_id" TEXT,
  "explicitly_created_at" TEXT,
  CONSTRAINT "chat_session_pkey" PRIMARY KEY (id),
  CONSTRAINT "chat_session_status_check" CHECK (((status IN ('active', 'archived'))))
) STRICT;

CREATE TABLE "chat_submission_receipt" (
  "chat_session_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "initiator_user_id" TEXT NOT NULL,
  "actor_type" TEXT NOT NULL,
  "actor_id" TEXT NOT NULL,
  "submission_id" TEXT NOT NULL,
  "request_fingerprint" BLOB NOT NULL,
  "response" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now())
) STRICT;

CREATE TABLE "chat_task_supplement" (
  "task_id" TEXT NOT NULL,
  "message_id" TEXT NOT NULL,
  "chat_session_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "author_id" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "chat_task_supplement_status_check" CHECK (((status IN ('pending', 'delivering', 'delivered', 'requeued', 'withdrawn'))))
) STRICT;

CREATE TABLE "chat_wakeup" (
  "id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "chat_session_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "requester_id" TEXT NOT NULL,
  "source_task_id" TEXT,
  "source_message_id" TEXT,
  "title" TEXT NOT NULL,
  "instruction" TEXT NOT NULL,
  "kind" TEXT NOT NULL,
  "condition" TEXT,
  "condition_state" TEXT NOT NULL DEFAULT (''),
  "interval_seconds" INTEGER,
  "fire_at" TEXT,
  "next_eval_at" TEXT NOT NULL,
  "expires_at" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('active'),
  "end_reason" TEXT,
  "ended_at" TEXT,
  "check_count" INTEGER NOT NULL DEFAULT (0),
  "last_check_note" TEXT,
  "last_checked_at" TEXT,
  "last_checkin_task_id" TEXT,
  "last_task_id" TEXT,
  "last_fired_at" TEXT,
  "last_error" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "chat_wakeup_check" CHECK ((((kind = 'condition') = (NOT condition IS NULL)))),
  CONSTRAINT "chat_wakeup_check1" CHECK ((((kind = 'at') = (NOT fire_at IS NULL)))),
  CONSTRAINT "chat_wakeup_check2" CHECK ((((kind = 'check') = (NOT interval_seconds IS NULL)))),
  CONSTRAINT "chat_wakeup_kind_check" CHECK (((kind IN ('condition', 'at', 'check')))),
  CONSTRAINT "chat_wakeup_pkey" PRIMARY KEY (id),
  CONSTRAINT "chat_wakeup_status_check" CHECK (((status IN ('active', 'fired', 'expired', 'cancelled', 'failed'))))
) STRICT;

CREATE TABLE "client_usage_daily" (
  "user_id" TEXT NOT NULL,
  "client_type" TEXT NOT NULL,
  "install_id" TEXT NOT NULL,
  "activity_date" TEXT NOT NULL,
  "workspace_id" TEXT,
  "client_version" TEXT NOT NULL,
  "os" TEXT NOT NULL,
  "first_active_at" TEXT NOT NULL,
  "last_active_at" TEXT NOT NULL,
  "runtime_probed_at" TEXT,
  "probe_result" TEXT,
  "runtime_count" INTEGER,
  "provider_summary" TEXT,
  "online_count" INTEGER,
  "offline_count" INTEGER,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "client_usage_daily_check" CHECK (((first_active_at <= last_active_at))),
  CONSTRAINT "client_usage_daily_check1" CHECK (((((runtime_probed_at IS NULL) AND (probe_result IS NULL) AND (runtime_count IS NULL) AND (provider_summary IS NULL) AND (online_count IS NULL) AND (offline_count IS NULL)) OR ((NOT runtime_probed_at IS NULL) AND (probe_result = 'error') AND (runtime_count IS NULL) AND (provider_summary IS NULL) AND (online_count IS NULL) AND (offline_count IS NULL)) OR ((NOT runtime_probed_at IS NULL) AND (probe_result = 'success') AND (NOT runtime_count IS NULL) AND (NOT provider_summary IS NULL) AND (NOT online_count IS NULL) AND (NOT offline_count IS NULL) AND ((online_count + offline_count) = runtime_count) AND (NATIVE_JSON_TYPEOF(provider_summary) = 'object'))))),
  CONSTRAINT "client_usage_daily_client_type_check" CHECK (((client_type IN ('web', 'desktop')))),
  CONSTRAINT "client_usage_daily_offline_count_check" CHECK (((offline_count >= 0))),
  CONSTRAINT "client_usage_daily_online_count_check" CHECK (((online_count >= 0))),
  CONSTRAINT "client_usage_daily_pkey" PRIMARY KEY (user_id, client_type, install_id, activity_date),
  CONSTRAINT "client_usage_daily_probe_result_check" CHECK (((probe_result IN ('success', 'error')))),
  CONSTRAINT "client_usage_daily_runtime_count_check" CHECK (((runtime_count >= 0)))
) STRICT;

CREATE TABLE "cloud_agent_connection" (
  "workspace_id" TEXT NOT NULL,
  "provider" TEXT NOT NULL,
  "owner_id" TEXT NOT NULL,
  "token_id" TEXT NOT NULL,
  "config_encrypted" TEXT NOT NULL,
  "journal_encrypted" TEXT NOT NULL DEFAULT (''),
  "enabled" INTEGER NOT NULL DEFAULT (TRUE),
  "revision" INTEGER NOT NULL DEFAULT (1),
  "status" TEXT NOT NULL DEFAULT ('starting'),
  "last_error" TEXT NOT NULL DEFAULT (''),
  "busy_until" TEXT,
  "updated_at" TEXT NOT NULL DEFAULT (native_now())
) STRICT;

CREATE TABLE "comment" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "issue_id" TEXT NOT NULL,
  "author_type" TEXT NOT NULL,
  "author_id" TEXT NOT NULL,
  "content" TEXT NOT NULL,
  "type" TEXT NOT NULL DEFAULT ('comment'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "parent_id" TEXT,
  "workspace_id" TEXT NOT NULL,
  "resolved_at" TEXT,
  "resolved_by_type" TEXT,
  "resolved_by_id" TEXT,
  "source_task_id" TEXT,
  "quick_action_id" TEXT,
  "via_plugin_id" TEXT,
  "revision" INTEGER NOT NULL DEFAULT (1),
  "recovery_settled_at" TEXT,
  "deleted_at" TEXT,
  "suppressed_agent_ids" TEXT,
  CONSTRAINT "comment_author_type_check" CHECK (((author_type IN ('member', 'agent', 'system', 'plugin')))),
  CONSTRAINT "comment_pkey" PRIMARY KEY (id),
  CONSTRAINT "comment_resolved_consistency" CHECK (((((resolved_at IS NULL) AND (resolved_by_type IS NULL) AND (resolved_by_id IS NULL)) OR ((NOT resolved_at IS NULL) AND (NOT resolved_by_type IS NULL) AND (NOT resolved_by_id IS NULL))))),
  CONSTRAINT "comment_type_check" CHECK (((type IN ('comment', 'status_change', 'progress_update', 'system'))))
) STRICT;

CREATE TABLE "comment_idempotency_receipt" (
  "workspace_id" TEXT NOT NULL,
  "actor_type" TEXT NOT NULL,
  "actor_id" TEXT NOT NULL,
  "idempotency_key" TEXT NOT NULL,
  "issue_id" TEXT NOT NULL,
  "comment_id" TEXT NOT NULL,
  "request_fingerprint" BLOB NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "comment_idempotency_receipt_idempotency_key_check" CHECK ((((LENGTH(idempotency_key) >= 1) AND (LENGTH(idempotency_key) <= 255))))
) STRICT;

CREATE TABLE "comment_reaction" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "comment_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "actor_type" TEXT NOT NULL,
  "actor_id" TEXT NOT NULL,
  "emoji" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "comment_reaction_actor_type_check" CHECK (((actor_type IN ('member', 'agent')))),
  CONSTRAINT "comment_reaction_comment_id_actor_type_actor_id_emoji_key" UNIQUE (comment_id, actor_type, actor_id, emoji),
  CONSTRAINT "comment_reaction_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "contact_sales_inquiry" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "first_name" TEXT NOT NULL,
  "last_name" TEXT NOT NULL,
  "business_email" TEXT NOT NULL,
  "company_name" TEXT NOT NULL,
  "company_size" TEXT NOT NULL,
  "country_region" TEXT NOT NULL,
  "use_case" TEXT NOT NULL,
  "goals" TEXT NOT NULL DEFAULT (''),
  "consent_outreach" INTEGER NOT NULL DEFAULT (FALSE),
  "consent_updates" INTEGER NOT NULL DEFAULT (FALSE),
  "submitter_ip" TEXT,
  "user_agent" TEXT NOT NULL DEFAULT (''),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "contact_sales_inquiry_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "daemon_connection" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "agent_id" TEXT NOT NULL,
  "daemon_id" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('disconnected'),
  "last_heartbeat_at" TEXT,
  "runtime_info" TEXT NOT NULL DEFAULT ('{}'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "daemon_connection_pkey" PRIMARY KEY (id),
  CONSTRAINT "daemon_connection_status_check" CHECK (((status IN ('connected', 'disconnected')))),
  CONSTRAINT "uq_daemon_agent" UNIQUE (agent_id, daemon_id)
) STRICT;

CREATE TABLE "daemon_token" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "token_hash" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "daemon_id" TEXT NOT NULL,
  "expires_at" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "owner_id" TEXT,
  CONSTRAINT "daemon_token_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "dashboard_range_view" (
  "workspace_id" TEXT NOT NULL,
  "day" TEXT NOT NULL,
  "requested_days" INTEGER NOT NULL,
  "returned_days" INTEGER NOT NULL,
  "view_count" INTEGER NOT NULL DEFAULT (0),
  "observed_over_limit_count" INTEGER NOT NULL DEFAULT (0),
  "degraded_over_limit_count" INTEGER NOT NULL DEFAULT (0),
  "truncated_count" INTEGER NOT NULL DEFAULT (0),
  "last_limit_days" INTEGER,
  "last_action" TEXT NOT NULL,
  "last_reason" TEXT NOT NULL,
  "first_viewed_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_viewed_at" TEXT NOT NULL DEFAULT (native_now()),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "dashboard_range_view_degraded_over_limit_count_check" CHECK (((degraded_over_limit_count >= 0))),
  CONSTRAINT "dashboard_range_view_observed_over_limit_count_check" CHECK (((observed_over_limit_count >= 0))),
  CONSTRAINT "dashboard_range_view_requested_days_check" CHECK (((requested_days > 0))),
  CONSTRAINT "dashboard_range_view_returned_days_check" CHECK (((returned_days > 0))),
  CONSTRAINT "dashboard_range_view_truncated_count_check" CHECK (((truncated_count >= 0))),
  CONSTRAINT "dashboard_range_view_view_count_check" CHECK (((view_count >= 0)))
) STRICT;

CREATE TABLE "data_encryption_key" (
  "id" INTEGER NOT NULL,
  "wrapped_key" BLOB NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "data_encryption_key_id_check" CHECK (((id > 0))),
  CONSTRAINT "data_encryption_key_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "dingtalk_bot_identity" (
  "workspace_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "bot_name" TEXT NOT NULL DEFAULT (''),
  "bot_identity_issue" TEXT NOT NULL DEFAULT (''),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now())
) STRICT;

CREATE TABLE "dingtalk_group_presence" (
  "workspace_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "conversation_id" TEXT NOT NULL,
  "conversation_title" TEXT NOT NULL DEFAULT (''),
  "bot_name" TEXT NOT NULL DEFAULT (''),
  "bot_identity_issue" TEXT NOT NULL DEFAULT (''),
  "first_seen_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_active_at" TEXT,
  "mention_count" INTEGER NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "dingtalk_group_presence_mention_count_check" CHECK (((mention_count >= 0)))
) STRICT;

CREATE TABLE "dingtalk_group_route" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "conversation_id" TEXT NOT NULL,
  "conversation_title" TEXT NOT NULL DEFAULT (''),
  "agent_id" TEXT NOT NULL,
  "revision" INTEGER NOT NULL DEFAULT (1),
  "discovered_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now())
) STRICT;

CREATE TABLE "doc" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "folder_id" TEXT,
  "title" TEXT NOT NULL DEFAULT (''),
  "content" TEXT NOT NULL DEFAULT (''),
  "revision" INTEGER NOT NULL DEFAULT (1),
  "version_count" INTEGER NOT NULL DEFAULT (1),
  "created_by_type" TEXT NOT NULL,
  "created_by_id" TEXT NOT NULL,
  "updated_by_type" TEXT NOT NULL,
  "updated_by_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "doc_created_by_type_check" CHECK (((created_by_type IN ('member', 'agent')))),
  CONSTRAINT "doc_pkey" PRIMARY KEY (id),
  CONSTRAINT "doc_title_check" CHECK (((LENGTH(title) <= 300))),
  CONSTRAINT "doc_updated_by_type_check" CHECK (((updated_by_type IN ('member', 'agent'))))
) STRICT;

CREATE TABLE "doc_collab_state" (
  "doc_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "ystate" BLOB NOT NULL,
  "revision" INTEGER NOT NULL,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "doc_collab_state_pkey" PRIMARY KEY (doc_id)
) STRICT;

CREATE TABLE "doc_comment" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "doc_id" TEXT NOT NULL,
  "parent_id" TEXT,
  "author_type" TEXT NOT NULL,
  "author_id" TEXT NOT NULL,
  "content" TEXT NOT NULL,
  "anchor_quote" TEXT NOT NULL DEFAULT (''),
  "anchor_prefix" TEXT NOT NULL DEFAULT (''),
  "anchor_suffix" TEXT NOT NULL DEFAULT (''),
  "resolved_at" TEXT,
  "resolved_by_type" TEXT,
  "resolved_by_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "source_task_id" TEXT,
  CONSTRAINT "doc_comment_anchor_prefix_check" CHECK (((LENGTH(anchor_prefix) <= 64))),
  CONSTRAINT "doc_comment_anchor_quote_check" CHECK (((LENGTH(anchor_quote) <= 4000))),
  CONSTRAINT "doc_comment_anchor_suffix_check" CHECK (((LENGTH(anchor_suffix) <= 64))),
  CONSTRAINT "doc_comment_author_type_check" CHECK (((author_type IN ('member', 'agent')))),
  CONSTRAINT "doc_comment_content_check" CHECK ((((LENGTH(content) >= 1) AND (LENGTH(content) <= 20000)))),
  CONSTRAINT "doc_comment_pkey" PRIMARY KEY (id),
  CONSTRAINT "doc_comment_resolved_by_type_check" CHECK (((resolved_by_type IN ('member', 'agent'))))
) STRICT;

CREATE TABLE "doc_folder" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "parent_id" TEXT,
  "title" TEXT NOT NULL,
  "created_by_type" TEXT NOT NULL,
  "created_by_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "doc_folder_created_by_type_check" CHECK (((created_by_type IN ('member', 'agent')))),
  CONSTRAINT "doc_folder_pkey" PRIMARY KEY (id),
  CONSTRAINT "doc_folder_title_check" CHECK ((((LENGTH(title) >= 1) AND (LENGTH(title) <= 200))))
) STRICT;

CREATE TABLE "doc_revision" (
  "doc_id" TEXT NOT NULL,
  "revision" INTEGER NOT NULL,
  "content" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "doc_revision_pkey" PRIMARY KEY (doc_id, revision)
) STRICT;

CREATE TABLE "doc_version" (
  "doc_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "number" INTEGER NOT NULL,
  "title" TEXT NOT NULL DEFAULT (''),
  "content" TEXT NOT NULL DEFAULT (''),
  "author_type" TEXT NOT NULL,
  "author_id" TEXT NOT NULL,
  "message" TEXT NOT NULL DEFAULT (''),
  "action" TEXT NOT NULL DEFAULT ('edit'),
  "action_ref" INTEGER,
  "task_id" TEXT,
  "issue_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "contributors" TEXT NOT NULL DEFAULT ('[]'),
  CONSTRAINT "doc_version_action_check" CHECK (((action IN ('create', 'edit', 'restore')))),
  CONSTRAINT "doc_version_author_type_check" CHECK (((author_type IN ('member', 'agent')))),
  CONSTRAINT "doc_version_message_check" CHECK (((LENGTH(message) <= 500))),
  CONSTRAINT "doc_version_pkey" PRIMARY KEY (doc_id, number)
) STRICT;

CREATE TABLE "entitlement_feature_attempt" (
  "workspace_id" TEXT NOT NULL,
  "feature" TEXT NOT NULL,
  "day" TEXT NOT NULL,
  "observed_count" INTEGER NOT NULL DEFAULT (0),
  "degraded_count" INTEGER NOT NULL DEFAULT (0),
  "enforced_count" INTEGER NOT NULL DEFAULT (0),
  "last_operation" TEXT NOT NULL,
  "last_action" TEXT NOT NULL,
  "last_reason" TEXT NOT NULL,
  "last_policy_revision" INTEGER NOT NULL DEFAULT (0),
  "last_subscription_version" INTEGER NOT NULL DEFAULT (0),
  "first_attempt_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_attempt_at" TEXT NOT NULL DEFAULT (native_now()),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "entitlement_feature_attempt_degraded_count_check" CHECK (((degraded_count >= 0))),
  CONSTRAINT "entitlement_feature_attempt_enforced_count_check" CHECK (((enforced_count >= 0))),
  CONSTRAINT "entitlement_feature_attempt_observed_count_check" CHECK (((observed_count >= 0)))
) STRICT;

CREATE TABLE "entitlement_limit_overage" (
  "workspace_id" TEXT NOT NULL,
  "gate" TEXT NOT NULL,
  "period_start" TEXT NOT NULL,
  "period_end" TEXT NOT NULL,
  "limit_value" INTEGER NOT NULL,
  "peak_usage" INTEGER NOT NULL,
  "observed_count" INTEGER NOT NULL DEFAULT (0),
  "enforced_count" INTEGER NOT NULL DEFAULT (0),
  "first_exceeded_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_exceeded_at" TEXT NOT NULL DEFAULT (native_now()),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "entitlement_limit_overage_check" CHECK (((period_start < period_end))),
  CONSTRAINT "entitlement_limit_overage_enforced_count_check" CHECK (((enforced_count >= 0))),
  CONSTRAINT "entitlement_limit_overage_limit_value_check" CHECK (((limit_value >= 0))),
  CONSTRAINT "entitlement_limit_overage_observed_count_check" CHECK (((observed_count >= 0))),
  CONSTRAINT "entitlement_limit_overage_peak_usage_check" CHECK (((peak_usage >= 0)))
) STRICT;

CREATE TABLE "feedback" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "user_id" TEXT NOT NULL,
  "workspace_id" TEXT,
  "message" TEXT NOT NULL,
  "metadata" TEXT NOT NULL DEFAULT ('{}'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "feedback_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "github_installation" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "installation_id" INTEGER NOT NULL,
  "account_login" TEXT NOT NULL,
  "account_type" TEXT NOT NULL DEFAULT ('User'),
  "account_avatar_url" TEXT,
  "connected_by_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "github_installation_account_type_check" CHECK (((account_type IN ('User', 'Organization')))),
  CONSTRAINT "github_installation_pkey" PRIMARY KEY (id),
  CONSTRAINT "github_installation_workspace_id_installation_id_key" UNIQUE (workspace_id, installation_id)
) STRICT;

CREATE TABLE "github_pending_check_suite" (
  "workspace_id" TEXT NOT NULL,
  "installation_id" INTEGER NOT NULL,
  "repo_owner" TEXT NOT NULL,
  "repo_name" TEXT NOT NULL,
  "pr_number" INTEGER NOT NULL,
  "suite_id" INTEGER NOT NULL,
  "head_sha" TEXT NOT NULL,
  "app_id" INTEGER NOT NULL,
  "conclusion" TEXT,
  "status" TEXT NOT NULL,
  "suite_updated_at" TEXT NOT NULL,
  "received_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "github_pending_check_suite_pkey" PRIMARY KEY (workspace_id, repo_owner, repo_name, pr_number, suite_id)
) STRICT;

CREATE TABLE "github_pending_installation" (
  "installation_id" INTEGER NOT NULL,
  "account_login" TEXT NOT NULL,
  "account_type" TEXT NOT NULL DEFAULT ('User'),
  "account_avatar_url" TEXT,
  "received_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "github_pending_installation_account_login_check" CHECK (((account_login <> ''))),
  CONSTRAINT "github_pending_installation_account_type_check" CHECK (((account_type IN ('User', 'Organization')))),
  CONSTRAINT "github_pending_installation_pkey" PRIMARY KEY (installation_id)
) STRICT;

CREATE TABLE "github_pull_request" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "installation_id" INTEGER NOT NULL,
  "repo_owner" TEXT NOT NULL,
  "repo_name" TEXT NOT NULL,
  "pr_number" INTEGER NOT NULL,
  "title" TEXT NOT NULL,
  "state" TEXT NOT NULL,
  "html_url" TEXT NOT NULL,
  "branch" TEXT,
  "author_login" TEXT,
  "author_avatar_url" TEXT,
  "merged_at" TEXT,
  "closed_at" TEXT,
  "pr_created_at" TEXT NOT NULL,
  "pr_updated_at" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "head_sha" TEXT NOT NULL DEFAULT (''),
  "mergeable_state" TEXT,
  "additions" INTEGER NOT NULL DEFAULT (0),
  "deletions" INTEGER NOT NULL DEFAULT (0),
  "changed_files" INTEGER NOT NULL DEFAULT (0),
  "api_mergeable" TEXT,
  "api_merge_state_status" TEXT,
  "checks_rollup_state" TEXT,
  "snapshot_head_sha" TEXT NOT NULL DEFAULT (''),
  "snapshot_fetched_at" TEXT,
  CONSTRAINT "github_pull_request_pkey" PRIMARY KEY (id),
  CONSTRAINT "github_pull_request_state_check" CHECK (((state IN ('open', 'closed', 'merged', 'draft')))),
  CONSTRAINT "github_pull_request_workspace_id_repo_owner_repo_name_pr_nu_key" UNIQUE (workspace_id, repo_owner, repo_name, pr_number)
) STRICT;

CREATE TABLE "github_pull_request_check_run" (
  "pr_id" TEXT NOT NULL,
  "head_sha" TEXT NOT NULL,
  "ordinal" INTEGER NOT NULL,
  "name" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "conclusion" TEXT,
  "details_url" TEXT,
  "is_status_context" INTEGER NOT NULL DEFAULT (FALSE)
) STRICT;

CREATE TABLE "github_pull_request_check_suite" (
  "pr_id" TEXT NOT NULL,
  "suite_id" INTEGER NOT NULL,
  "head_sha" TEXT NOT NULL,
  "app_id" INTEGER NOT NULL,
  "conclusion" TEXT,
  "status" TEXT NOT NULL,
  "updated_at" TEXT NOT NULL,
  CONSTRAINT "github_pull_request_check_suite_pkey" PRIMARY KEY (pr_id, suite_id)
) STRICT;

CREATE TABLE "inbox_item" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "recipient_type" TEXT NOT NULL,
  "recipient_id" TEXT NOT NULL,
  "type" TEXT NOT NULL,
  "severity" TEXT NOT NULL DEFAULT ('info'),
  "issue_id" TEXT,
  "title" TEXT NOT NULL,
  "body" TEXT,
  "read" INTEGER NOT NULL DEFAULT (FALSE),
  "archived" INTEGER NOT NULL DEFAULT (FALSE),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "actor_type" TEXT,
  "actor_id" TEXT,
  "details" TEXT DEFAULT ('{}'),
  "section" TEXT,
  "snoozed_until" TEXT,
  "snoozed_at" TEXT,
  "returned_at" TEXT,
  CONSTRAINT "inbox_item_pkey" PRIMARY KEY (id),
  CONSTRAINT "inbox_item_recipient_type_check" CHECK (((recipient_type IN ('member', 'agent')))),
  CONSTRAINT "inbox_item_severity_check" CHECK (((severity IN ('action_required', 'attention', 'info'))))
) STRICT;

CREATE TABLE "instance_telemetry_state" (
  "singleton" INTEGER NOT NULL DEFAULT (TRUE),
  "instance_id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "last_successful_day" TEXT,
  "pending_day" TEXT,
  "pending_body" BLOB,
  "next_attempt_at" TEXT,
  "attempt_count" INTEGER NOT NULL DEFAULT (0),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "instance_telemetry_state_attempt_count_check" CHECK (((attempt_count >= 0))),
  CONSTRAINT "instance_telemetry_state_check" CHECK (((((pending_day IS NULL) AND (pending_body IS NULL) AND (next_attempt_at IS NULL) AND (attempt_count = 0)) OR ((NOT pending_day IS NULL) AND (NOT pending_body IS NULL) AND (NOT next_attempt_at IS NULL))))),
  CONSTRAINT "instance_telemetry_state_pkey" PRIMARY KEY (singleton),
  CONSTRAINT "instance_telemetry_state_singleton_check" CHECK ((singleton))
) STRICT;

CREATE TABLE "issue" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "title" TEXT NOT NULL,
  "description" TEXT,
  "status" TEXT NOT NULL DEFAULT ('backlog'),
  "priority" TEXT NOT NULL DEFAULT ('none'),
  "assignee_type" TEXT,
  "assignee_id" TEXT,
  "creator_type" TEXT NOT NULL,
  "creator_id" TEXT NOT NULL,
  "parent_issue_id" TEXT,
  "acceptance_criteria" TEXT NOT NULL DEFAULT ('[]'),
  "context_refs" TEXT NOT NULL DEFAULT ('[]'),
  "position" REAL NOT NULL DEFAULT (0),
  "due_date" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "number" INTEGER NOT NULL DEFAULT (0),
  "project_id" TEXT,
  "origin_type" TEXT,
  "origin_id" TEXT,
  "first_executed_at" TEXT,
  "start_date" TEXT,
  "metadata" TEXT NOT NULL DEFAULT ('{}'),
  "stage" INTEGER,
  "properties" TEXT NOT NULL DEFAULT ('{}'),
  "revision" INTEGER NOT NULL DEFAULT (1),
  "last_activity_at" TEXT,
  "triage_state" TEXT,
  "duplicate_of_issue_id" TEXT,
  "requester_user_id" TEXT,
  "description_revision" INTEGER NOT NULL DEFAULT (0),
  CONSTRAINT "issue_assignee_type_check" CHECK (((assignee_type IN ('member', 'agent', 'squad')))),
  CONSTRAINT "issue_creator_type_check" CHECK (((creator_type IN ('member', 'agent')))),
  CONSTRAINT "issue_metadata_is_object" CHECK (((NATIVE_JSON_TYPEOF(metadata) = 'object'))),
  CONSTRAINT "issue_metadata_size_limit" CHECK (((LENGTH(CAST(metadata AS BLOB)) <= 8192))),
  CONSTRAINT "issue_origin_type_check" CHECK (((origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat')))),
  CONSTRAINT "issue_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_priority_check" CHECK (((priority IN ('urgent', 'high', 'medium', 'low', 'none')))),
  CONSTRAINT "issue_properties_is_object" CHECK (((NATIVE_JSON_TYPEOF(properties) = 'object'))),
  CONSTRAINT "issue_properties_size_limit" CHECK (((LENGTH(CAST(properties AS BLOB)) <= 16384))),
  CONSTRAINT "issue_stage_check" CHECK ((((stage IS NULL) OR (stage >= 1)))),
  CONSTRAINT "issue_status_format_check" CHECK (((NATIVE_REGEX(status, '^[a-z0-9][a-z0-9_]{0,31}$')))),
  CONSTRAINT "issue_triage_state_known" CHECK ((((triage_state IS NULL) OR (triage_state = 'pending')))),
  CONSTRAINT "uq_issue_workspace_number" UNIQUE (workspace_id, number)
) STRICT;

CREATE TABLE "issue_blocker" (
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT NOT NULL,
  "blocker_issue_id" TEXT NOT NULL,
  "created_by_type" TEXT NOT NULL,
  "created_by_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_blocker_check" CHECK (((issue_id <> blocker_issue_id)))
) STRICT;

CREATE TABLE "issue_child_event" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "parent_id" TEXT NOT NULL,
  "child_id" TEXT NOT NULL,
  "kind" TEXT NOT NULL,
  "source_task_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "claimed_at" TEXT,
  "processed_at" TEXT,
  CONSTRAINT "issue_child_event_kind_check" CHECK (((kind IN ('closed', 'reopened', 'attached', 'detached', 'restaged'))))
) STRICT;

CREATE TABLE "issue_dependency" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "issue_id" TEXT NOT NULL,
  "depends_on_issue_id" TEXT NOT NULL,
  "type" TEXT NOT NULL,
  CONSTRAINT "issue_dependency_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_dependency_type_check" CHECK (((type IN ('blocks', 'blocked_by', 'related'))))
) STRICT;

CREATE TABLE "issue_description_collab_state" (
  "issue_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "ystate" BLOB NOT NULL,
  "revision" INTEGER NOT NULL,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_description_collab_state_pkey" PRIMARY KEY (issue_id)
) STRICT;

CREATE TABLE "issue_description_revision" (
  "issue_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "revision" INTEGER NOT NULL,
  "content" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_description_revision_pkey" PRIMARY KEY (issue_id, revision)
) STRICT;

CREATE TABLE "issue_environment" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT NOT NULL,
  "task_id" TEXT NOT NULL,
  "runtime_id" TEXT,
  "agent_id" TEXT,
  "local_key" TEXT NOT NULL,
  "source" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "label" TEXT NOT NULL DEFAULT (''),
  "url" TEXT NOT NULL DEFAULT (''),
  "port" INTEGER,
  "state" TEXT NOT NULL,
  "detail" TEXT NOT NULL DEFAULT (''),
  "started_at" TEXT NOT NULL,
  "expires_at" TEXT,
  "last_seen_at" TEXT NOT NULL DEFAULT (native_now()),
  "ended_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "kind" TEXT NOT NULL DEFAULT ('server'),
  "repo" TEXT NOT NULL DEFAULT (''),
  "excerpt" TEXT NOT NULL DEFAULT (''),
  "controllable" INTEGER NOT NULL DEFAULT (FALSE),
  CONSTRAINT "issue_environment_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_environment_source_check" CHECK (((source IN ('config', 'detected')))),
  CONSTRAINT "issue_environment_state_check" CHECK (((state IN ('starting', 'running', 'exited', 'stopped'))))
) STRICT;

CREATE TABLE "issue_environment_command" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT NOT NULL,
  "runtime_id" TEXT NOT NULL,
  "environment_id" TEXT,
  "task_id" TEXT,
  "action" TEXT NOT NULL,
  "local_key" TEXT NOT NULL DEFAULT (''),
  "repo" TEXT NOT NULL DEFAULT (''),
  "name" TEXT NOT NULL DEFAULT (''),
  "actor_type" TEXT NOT NULL,
  "actor_id" TEXT,
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "error" TEXT NOT NULL DEFAULT (''),
  "output" TEXT,
  "result_key" TEXT NOT NULL DEFAULT (''),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "claimed_at" TEXT,
  "completed_at" TEXT,
  CONSTRAINT "issue_environment_command_action_check" CHECK (((action IN ('stop', 'restart', 'start', 'logs')))),
  CONSTRAINT "issue_environment_command_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_environment_command_status_check" CHECK (((status IN ('pending', 'claimed', 'succeeded', 'failed'))))
) STRICT;

CREATE TABLE "issue_environment_config" (
  "task_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT NOT NULL,
  "runtime_id" TEXT NOT NULL,
  "environments" TEXT NOT NULL DEFAULT ('[]'),
  "reported_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_environment_config_pkey" PRIMARY KEY (task_id)
) STRICT;

CREATE TABLE "issue_label" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "color" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "resource_type" TEXT NOT NULL DEFAULT ('issue'),
  "description" TEXT NOT NULL DEFAULT (''),
  CONSTRAINT "issue_label_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_label_resource_type_check" CHECK (((resource_type IN ('issue', 'agent', 'skill'))))
) STRICT;

CREATE TABLE "issue_pr_automation" (
  "issue_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "auto_complete_disabled" INTEGER NOT NULL DEFAULT (FALSE),
  "updated_by_type" TEXT,
  "updated_by_id" TEXT,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_pr_automation_pkey" PRIMARY KEY (issue_id)
) STRICT;

CREATE TABLE "issue_property" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "type" TEXT NOT NULL,
  "description" TEXT NOT NULL DEFAULT (''),
  "config" TEXT NOT NULL DEFAULT ('{}'),
  "position" REAL NOT NULL DEFAULT (0),
  "archived_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "icon" TEXT NOT NULL DEFAULT (''),
  CONSTRAINT "issue_property_config_check" CHECK (((NATIVE_JSON_TYPEOF(config) = 'object'))),
  CONSTRAINT "issue_property_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_property_type_check" CHECK (((type IN ('text', 'number', 'select', 'multi_select', 'date', 'checkbox', 'url', 'actor', 'multi_actor', 'multi_text', 'multi_url'))))
) STRICT;

CREATE TABLE "issue_pull_request" (
  "issue_id" TEXT NOT NULL,
  "pull_request_id" TEXT NOT NULL,
  "linked_by_type" TEXT,
  "linked_by_id" TEXT,
  "linked_at" TEXT NOT NULL DEFAULT (native_now()),
  "close_intent" INTEGER NOT NULL DEFAULT (FALSE),
  CONSTRAINT "issue_pull_request_pkey" PRIMARY KEY (issue_id, pull_request_id)
) STRICT;

CREATE TABLE "issue_pull_request_exclusion" (
  "issue_id" TEXT NOT NULL,
  "pull_request_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "excluded_by_type" TEXT,
  "excluded_by_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_pull_request_exclusion_pkey" PRIMARY KEY (issue_id, pull_request_id)
) STRICT;

CREATE TABLE "issue_reaction" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "issue_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "actor_type" TEXT NOT NULL,
  "actor_id" TEXT NOT NULL,
  "emoji" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_reaction_actor_type_check" CHECK (((actor_type IN ('member', 'agent')))),
  CONSTRAINT "issue_reaction_issue_id_actor_type_actor_id_emoji_key" UNIQUE (issue_id, actor_type, actor_id, emoji),
  CONSTRAINT "issue_reaction_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "issue_source_context" (
  "id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT,
  "origin_task_id" TEXT,
  "source_issue_id" TEXT NOT NULL,
  "anchor_comment_id" TEXT NOT NULL,
  "captured_by_user_id" TEXT NOT NULL,
  "snapshot_version" INTEGER NOT NULL,
  "snapshot" TEXT NOT NULL,
  "capture_digest" TEXT NOT NULL,
  "state" TEXT NOT NULL,
  "captured_at" TEXT NOT NULL DEFAULT (native_now()),
  "attached_at" TEXT,
  CONSTRAINT "issue_source_context_check" CHECK (((((state = 'pending') AND (issue_id IS NULL) AND (NOT origin_task_id IS NULL) AND (attached_at IS NULL)) OR ((state = 'attached') AND (NOT issue_id IS NULL) AND (NOT attached_at IS NULL)) OR ((state = 'abandoned') AND (issue_id IS NULL) AND (attached_at IS NULL))))),
  CONSTRAINT "issue_source_context_state_check" CHECK (((state IN ('pending', 'attached', 'abandoned'))))
) STRICT;

CREATE TABLE "issue_source_context_object_intent" (
  "storage_key" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "source_context_id" TEXT NOT NULL,
  "attachment_id" TEXT NOT NULL,
  "object_url" TEXT NOT NULL,
  "state" TEXT NOT NULL DEFAULT ('pending'),
  "lease_token" TEXT,
  "lease_expires_at" TEXT,
  "next_attempt_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_error" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_source_context_object_intent_state_check" CHECK (((state IN ('pending', 'deleting'))))
) STRICT;

CREATE TABLE "issue_status" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "key" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "description" TEXT NOT NULL DEFAULT (''),
  "category" TEXT NOT NULL,
  "color" TEXT NOT NULL,
  "is_system" INTEGER NOT NULL DEFAULT (FALSE),
  "position" REAL NOT NULL DEFAULT (0),
  "archived_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "icon" TEXT NOT NULL DEFAULT (''),
  CONSTRAINT "issue_status_category_check" CHECK (((category IN ('unstarted', 'started', 'done', 'closed')))),
  CONSTRAINT "issue_status_color_check" CHECK (((NATIVE_REGEX(color, '^#[0-9a-f]{6}$')))),
  CONSTRAINT "issue_status_description_check" CHECK (((LENGTH(description) <= 256))),
  CONSTRAINT "issue_status_key_check" CHECK (((NATIVE_REGEX(key, '^[a-z0-9][a-z0-9_]{0,31}$')))),
  CONSTRAINT "issue_status_name_check" CHECK ((((LENGTH(name) >= 1) AND (LENGTH(name) <= 64)))),
  CONSTRAINT "issue_status_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_status_system_is_canonical" CHECK ((((NOT is_system) OR ((((((((key = 'backlog') AND (category = 'unstarted')) OR ((key = 'todo') AND (category = 'unstarted'))) OR ((key = 'in_progress') AND (category = 'started'))) OR ((key = 'in_review') AND (category = 'started'))) OR ((key = 'blocked') AND (category = 'started'))) OR ((key = 'done') AND (category = 'done'))) OR ((key = 'cancelled') AND (category = 'closed')))))),
  CONSTRAINT "issue_status_system_not_archivable" CHECK ((((NOT is_system) OR (archived_at IS NULL))))
) STRICT;

CREATE TABLE "issue_subscriber" (
  "issue_id" TEXT NOT NULL,
  "user_type" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "reason" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "unsubscribed_at" TEXT,
  "opt_out_scope" TEXT,
  CONSTRAINT "issue_subscriber_opt_out_scope_check" CHECK (((opt_out_scope IN ('issue', 'subtree')))),
  CONSTRAINT "issue_subscriber_pkey" PRIMARY KEY (issue_id, user_type, user_id),
  CONSTRAINT "issue_subscriber_reason_check" CHECK (((reason IN ('creator', 'assignee', 'commenter', 'mentioned', 'manual', 'autopilot', 'delegated')))),
  CONSTRAINT "issue_subscriber_user_type_check" CHECK (((user_type IN ('member', 'agent'))))
) STRICT;

CREATE TABLE "issue_to_label" (
  "issue_id" TEXT NOT NULL,
  "label_id" TEXT NOT NULL,
  CONSTRAINT "issue_to_label_pkey" PRIMARY KEY (issue_id, label_id)
) STRICT;

CREATE TABLE "issue_unread" (
  "workspace_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "issue_id" TEXT NOT NULL,
  "outcome" TEXT NOT NULL,
  "agent_id" TEXT,
  "task_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_unread_outcome_check" CHECK (((outcome IN ('completed', 'failed', 'manual')))),
  CONSTRAINT "issue_unread_pkey" PRIMARY KEY (workspace_id, user_id, issue_id)
) STRICT;

CREATE TABLE "issue_vcs_pull_request" (
  "issue_id" TEXT NOT NULL,
  "pull_request_id" TEXT NOT NULL,
  "close_intent" INTEGER NOT NULL DEFAULT (FALSE),
  "linked_by_type" TEXT,
  "linked_by_id" TEXT,
  "linked_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_vcs_pull_request_pkey" PRIMARY KEY (issue_id, pull_request_id)
) STRICT;

CREATE TABLE "issue_view" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "owner_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "scope_type" TEXT NOT NULL,
  "scope_id" TEXT,
  "scope_variant" TEXT,
  "visibility" TEXT NOT NULL DEFAULT ('private'),
  "definition_version" INTEGER NOT NULL DEFAULT (1),
  "query" TEXT NOT NULL,
  "display" TEXT NOT NULL DEFAULT ('{}'),
  "revision" INTEGER NOT NULL DEFAULT (1),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_view_check" CHECK (((((scope_type = 'project') AND (NOT scope_id IS NULL)) OR ((scope_type IN ('workspace', 'my')) AND (scope_id IS NULL))))),
  CONSTRAINT "issue_view_check2" CHECK ((((scope_type <> 'my') OR (visibility = 'private')))),
  CONSTRAINT "issue_view_display_check" CHECK (((NATIVE_JSON_TYPEOF(display) = 'object'))),
  CONSTRAINT "issue_view_name_check" CHECK ((((LENGTH(name) >= 1) AND (LENGTH(name) <= 80)))),
  CONSTRAINT "issue_view_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_view_query_check" CHECK (((NATIVE_JSON_TYPEOF(query) = 'object'))),
  CONSTRAINT "issue_view_scope_type_check" CHECK (((scope_type IN ('workspace', 'my', 'project')))),
  CONSTRAINT "issue_view_scope_variant_check" CHECK (((scope_variant IN ('assigned', 'created', 'involved', 'any', 'members', 'agents')))),
  CONSTRAINT "issue_view_scope_variant_pairing" CHECK (((((scope_type = 'my') AND (scope_variant IN ('assigned', 'created', 'involved', 'any'))) OR ((scope_type = 'workspace') AND ((scope_variant IS NULL) OR (scope_variant IN ('members', 'agents')))) OR ((scope_type = 'project') AND ((scope_variant IS NULL) OR (scope_variant IN ('members', 'agents'))))))),
  CONSTRAINT "issue_view_visibility_check" CHECK (((visibility IN ('private', 'workspace'))))
) STRICT;

CREATE TABLE "issue_view_preference" (
  "workspace_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "scope_type" TEXT NOT NULL,
  "scope_id" TEXT NOT NULL,
  "prefs" TEXT NOT NULL DEFAULT ('{}'),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "issue_view_preference_pkey" PRIMARY KEY (workspace_id, user_id, scope_type, scope_id),
  CONSTRAINT "issue_view_preference_prefs_check" CHECK (((NATIVE_JSON_TYPEOF(prefs) = 'object'))),
  CONSTRAINT "issue_view_preference_scope_type_check" CHECK (((scope_type IN ('workspace', 'my', 'project', 'sidebar', 'sidebar_projects', 'projects_page'))))
) STRICT;

CREATE TABLE "issue_wakeup" (
  "id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT NOT NULL,
  "agent_id" TEXT,
  "created_by" TEXT,
  "source_task_id" TEXT,
  "parent_comment_id" TEXT,
  "instruction" TEXT NOT NULL,
  "kind" TEXT NOT NULL,
  "mode" TEXT NOT NULL,
  "event_types" TEXT NOT NULL DEFAULT ('[]'),
  "filter_agent_id" TEXT,
  "filter_task_id" TEXT,
  "interval_seconds" INTEGER,
  "cron_expression" TEXT,
  "timezone" TEXT NOT NULL DEFAULT ('UTC'),
  "next_fire_at" TEXT,
  "enabled" INTEGER NOT NULL DEFAULT (TRUE),
  "disabled_at" TEXT,
  "revision" INTEGER NOT NULL DEFAULT (1),
  "last_task_id" TEXT,
  "last_error" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "filter_actor_type" TEXT,
  "filter_actor_id" TEXT,
  "expires_at" TEXT,
  "expiry_seconds" INTEGER,
  "on_timeout" TEXT,
  "timed_out_at" TEXT,
  "system_rule" TEXT,
  "customized_at" TEXT,
  "condition" TEXT,
  "condition_state" TEXT NOT NULL DEFAULT (''),
  "max_fires" INTEGER,
  "fire_count" INTEGER NOT NULL DEFAULT (0),
  "paused_reason" TEXT,
  CONSTRAINT "issue_wakeup_actor_filter" CHECK (((((filter_actor_type IS NULL) AND (filter_actor_id IS NULL)) OR ((NOT filter_actor_type IS NULL) AND (filter_actor_type IN ('member', 'agent')) AND (NOT filter_actor_id IS NULL) AND (kind = 'event'))))),
  CONSTRAINT "issue_wakeup_kind_check" CHECK (((kind IN ('event', 'at', 'every', 'cron')))),
  CONSTRAINT "issue_wakeup_max_fires_check" CHECK ((((max_fires >= 1) AND (max_fires <= 1000)))),
  CONSTRAINT "issue_wakeup_mode_check" CHECK (((mode IN ('once', 'continuous')))),
  CONSTRAINT "issue_wakeup_on_timeout_check" CHECK (((on_timeout IN ('wake', 'end')))),
  CONSTRAINT "issue_wakeup_paused_reason_check" CHECK (((paused_reason IN ('max_fires', 'loop', 'rate')))),
  CONSTRAINT "issue_wakeup_system_rule_check" CHECK (((system_rule IN ('child_done', 'blockers_done'))))
) STRICT;

CREATE TABLE "issue_wakeup_receipt" (
  "id" TEXT NOT NULL,
  "wakeup_id" TEXT NOT NULL,
  "revision" INTEGER NOT NULL,
  "event_key" TEXT NOT NULL,
  "event_type" TEXT NOT NULL,
  "payload" TEXT NOT NULL,
  "task_id" TEXT,
  "processed_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "coalesce_key" TEXT
) STRICT;

CREATE TABLE "issue_workflow" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "description" TEXT NOT NULL DEFAULT (''),
  "initial_status_key" TEXT NOT NULL,
  "steps" TEXT NOT NULL DEFAULT ('[]'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "is_default" INTEGER NOT NULL DEFAULT (FALSE),
  "owner_id" TEXT,
  CONSTRAINT "issue_workflow_description_check" CHECK (((LENGTH(description) <= 256))),
  CONSTRAINT "issue_workflow_name_check" CHECK ((((LENGTH(name) >= 1) AND (LENGTH(name) <= 64)))),
  CONSTRAINT "issue_workflow_pkey" PRIMARY KEY (id),
  CONSTRAINT "issue_workflow_steps_check" CHECK (((NATIVE_JSON_TYPEOF(steps) = 'array')))
) STRICT;

CREATE TABLE "lark_binding_token" (
  "token_hash" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "lark_open_id" TEXT NOT NULL,
  "expires_at" TEXT NOT NULL,
  "consumed_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "lark_binding_token_pkey" PRIMARY KEY (token_hash),
  CONSTRAINT "lark_binding_token_ttl_cap" CHECK (((expires_at <= (NATIVE_DATEADD(created_at, NATIVE_INTERVAL('00:15:00'))))))
) STRICT;

CREATE TABLE "lark_chat_session_binding" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "chat_session_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "lark_chat_id" TEXT NOT NULL,
  "lark_chat_type" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_lark_message_id" TEXT,
  "last_lark_thread_id" TEXT,
  CONSTRAINT "lark_chat_session_binding_chat_session_id_key" UNIQUE (chat_session_id),
  CONSTRAINT "lark_chat_session_binding_installation_id_lark_chat_id_key" UNIQUE (installation_id, lark_chat_id),
  CONSTRAINT "lark_chat_session_binding_lark_chat_type_check" CHECK (((lark_chat_type IN ('p2p', 'group')))),
  CONSTRAINT "lark_chat_session_binding_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "lark_inbound_audit" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "installation_id" TEXT,
  "lark_chat_id" TEXT,
  "event_type" TEXT NOT NULL,
  "lark_event_id" TEXT,
  "lark_message_id" TEXT,
  "drop_reason" TEXT NOT NULL,
  "received_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "lark_inbound_audit_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "lark_inbound_message_dedup" (
  "installation_id" TEXT NOT NULL,
  "message_id" TEXT NOT NULL,
  "received_at" TEXT NOT NULL DEFAULT (native_now()),
  "processed_at" TEXT,
  "claim_token" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  CONSTRAINT "lark_inbound_message_dedup_pkey" PRIMARY KEY (installation_id, message_id)
) STRICT;

CREATE TABLE "lark_installation" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "app_id" TEXT NOT NULL,
  "app_secret_encrypted" BLOB NOT NULL,
  "tenant_key" TEXT,
  "bot_open_id" TEXT NOT NULL,
  "installer_user_id" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('active'),
  "ws_lease_token" TEXT,
  "ws_lease_expires_at" TEXT,
  "installed_at" TEXT NOT NULL DEFAULT (native_now()),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "bot_union_id" TEXT,
  "region" TEXT NOT NULL DEFAULT ('feishu'),
  CONSTRAINT "lark_installation_app_id_key" UNIQUE (app_id),
  CONSTRAINT "lark_installation_id_workspace_id_key" UNIQUE (id, workspace_id),
  CONSTRAINT "lark_installation_pkey" PRIMARY KEY (id),
  CONSTRAINT "lark_installation_region_check" CHECK (((region IN ('feishu', 'lark')))),
  CONSTRAINT "lark_installation_status_check" CHECK (((status IN ('active', 'revoked')))),
  CONSTRAINT "lark_installation_workspace_id_agent_id_key" UNIQUE (workspace_id, agent_id)
) STRICT;

CREATE TABLE "lark_outbound_card_message" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "chat_session_id" TEXT NOT NULL,
  "task_id" TEXT,
  "lark_chat_id" TEXT NOT NULL,
  "lark_card_message_id" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "last_patched_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "lark_outbound_card_message_pkey" PRIMARY KEY (id),
  CONSTRAINT "lark_outbound_card_message_status_check" CHECK (((status IN ('pending', 'streaming', 'final', 'error'))))
) STRICT;

CREATE TABLE "lark_user_binding" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "multica_user_id" TEXT NOT NULL,
  "installation_id" TEXT NOT NULL,
  "lark_open_id" TEXT NOT NULL,
  "union_id" TEXT,
  "bound_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "lark_user_binding_installation_id_lark_open_id_key" UNIQUE (installation_id, lark_open_id),
  CONSTRAINT "lark_user_binding_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "maintenance_job" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "job_type" TEXT NOT NULL,
  "job_version" INTEGER NOT NULL,
  "scope_key" TEXT NOT NULL,
  "idempotency_key" TEXT NOT NULL,
  "request_hash" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "revision" INTEGER NOT NULL DEFAULT (0),
  "dry_run" INTEGER NOT NULL DEFAULT (TRUE),
  "options" TEXT NOT NULL,
  "parameters" TEXT NOT NULL DEFAULT ('{}'),
  "checkpoint" TEXT NOT NULL DEFAULT ('{}'),
  "progress" TEXT NOT NULL DEFAULT ('{}'),
  "result" TEXT NOT NULL DEFAULT ('{}'),
  "last_error" TEXT NOT NULL DEFAULT (''),
  "next_allowed_at" TEXT NOT NULL DEFAULT (native_now()),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "completed_at" TEXT,
  CONSTRAINT "maintenance_job_check" CHECK ((((NATIVE_JSON_TYPEOF(options) = 'object') AND (NATIVE_JSON_TYPEOF(parameters) = 'object') AND (NATIVE_JSON_TYPEOF(checkpoint) = 'object') AND (NATIVE_JSON_TYPEOF(progress) = 'object') AND (NATIVE_JSON_TYPEOF(result) = 'object')))),
  CONSTRAINT "maintenance_job_job_version_check" CHECK (((job_version > 0))),
  CONSTRAINT "maintenance_job_status_check" CHECK (((status IN ('ready', 'paused', 'completed', 'cancelled'))))
) STRICT;

CREATE TABLE "member" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "role" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "pinned_at" TEXT,
  CONSTRAINT "member_pkey" PRIMARY KEY (id),
  CONSTRAINT "member_role_check" CHECK (((role IN ('owner', 'admin', 'member', 'guest')))),
  CONSTRAINT "member_workspace_id_user_id_key" UNIQUE (workspace_id, user_id)
) STRICT;

CREATE TABLE "member_delegation_day" (
  "user_id" TEXT NOT NULL,
  "activity_date" TEXT NOT NULL,
  CONSTRAINT "member_delegation_day_pkey" PRIMARY KEY (user_id, activity_date)
) STRICT;

CREATE TABLE "member_search_access" (
  "workspace_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "changed_xid" INTEGER NOT NULL,
  "changed_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "member_search_access_pkey" PRIMARY KEY (workspace_id, user_id)
) STRICT;

CREATE TABLE "notification_preference" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "preferences" TEXT NOT NULL DEFAULT ('{}'),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "notification_preference_pkey" PRIMARY KEY (id),
  CONSTRAINT "notification_preference_workspace_id_user_id_key" UNIQUE (workspace_id, user_id)
) STRICT;

CREATE TABLE "personal_access_token" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "user_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "token_hash" TEXT NOT NULL,
  "token_prefix" TEXT NOT NULL,
  "expires_at" TEXT,
  "last_used_at" TEXT,
  "revoked" INTEGER NOT NULL DEFAULT (FALSE),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "personal_access_token_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "pinned_item" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "item_type" TEXT NOT NULL,
  "item_id" TEXT NOT NULL,
  "position" REAL NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "pinned_item_item_type_check" CHECK (((item_type IN ('issue', 'project', 'view')))),
  CONSTRAINT "pinned_item_pkey" PRIMARY KEY (id),
  CONSTRAINT "pinned_item_workspace_id_user_id_item_type_item_id_key" UNIQUE (workspace_id, user_id, item_type, item_id)
) STRICT;

CREATE TABLE "plugin_hook_schedule" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "installation_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "hook_key" TEXT NOT NULL,
  "cron_expression" TEXT NOT NULL,
  "timezone" TEXT NOT NULL,
  "generation" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "activated_at" TEXT NOT NULL DEFAULT (native_now()),
  "next_run_at" TEXT,
  "enabled" INTEGER NOT NULL DEFAULT (TRUE),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "plugin_hook_schedule_cron_expression_check" CHECK ((((LENGTH(cron_expression) >= 1) AND (LENGTH(cron_expression) <= 255)))),
  CONSTRAINT "plugin_hook_schedule_hook_key_check" CHECK ((((LENGTH(hook_key) >= 1) AND (LENGTH(hook_key) <= 128)))),
  CONSTRAINT "plugin_hook_schedule_pkey" PRIMARY KEY (id),
  CONSTRAINT "plugin_hook_schedule_timezone_check" CHECK ((((LENGTH(timezone) >= 1) AND (LENGTH(timezone) <= 255))))
) STRICT;

CREATE TABLE "plugin_installation" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "plugin_key" TEXT NOT NULL,
  "version" TEXT NOT NULL,
  "manifest" TEXT NOT NULL,
  "granted_scopes" TEXT NOT NULL DEFAULT ('[]'),
  "config" TEXT NOT NULL DEFAULT ('{}'),
  "enabled" INTEGER NOT NULL DEFAULT (TRUE),
  "installed_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "token_hash" TEXT,
  "token_rotated_at" TEXT,
  "mcp_approvals" TEXT NOT NULL DEFAULT ('{}'),
  "package_version_id" TEXT NOT NULL,
  CONSTRAINT "plugin_installation_config_check" CHECK (((NATIVE_JSON_TYPEOF(config) = 'object'))),
  CONSTRAINT "plugin_installation_granted_scopes_check" CHECK (((NATIVE_JSON_TYPEOF(granted_scopes) = 'array'))),
  CONSTRAINT "plugin_installation_manifest_check" CHECK (((NATIVE_JSON_TYPEOF(manifest) = 'object'))),
  CONSTRAINT "plugin_installation_mcp_approvals_check" CHECK (((NATIVE_JSON_TYPEOF(mcp_approvals) = 'object'))),
  CONSTRAINT "plugin_installation_pkey" PRIMARY KEY (id),
  CONSTRAINT "plugin_installation_plugin_key_check" CHECK ((((LENGTH(plugin_key) >= 3) AND (LENGTH(plugin_key) <= 255)))),
  CONSTRAINT "plugin_installation_version_check" CHECK ((((LENGTH(version) >= 1) AND (LENGTH(version) <= 64))))
) STRICT;

CREATE TABLE "plugin_invocation" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "installation_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "hook_key" TEXT NOT NULL,
  "trigger" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "event_type" TEXT,
  "attempt" INTEGER NOT NULL DEFAULT (1),
  "latency_ms" INTEGER NOT NULL DEFAULT (0),
  "error" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "delivery_id" TEXT,
  "planned_at" TEXT,
  CONSTRAINT "plugin_invocation_attempt_check" CHECK ((((attempt >= 1) AND (attempt <= 10)))),
  CONSTRAINT "plugin_invocation_delivery_id_check" CHECK ((((delivery_id IS NULL) OR ((LENGTH(delivery_id) >= 1) AND (LENGTH(delivery_id) <= 128))))),
  CONSTRAINT "plugin_invocation_error_check" CHECK ((((error IS NULL) OR (LENGTH(error) <= 500)))),
  CONSTRAINT "plugin_invocation_hook_key_check" CHECK ((((LENGTH(hook_key) >= 1) AND (LENGTH(hook_key) <= 128)))),
  CONSTRAINT "plugin_invocation_latency_ms_check" CHECK (((latency_ms >= 0))),
  CONSTRAINT "plugin_invocation_pkey" PRIMARY KEY (id),
  CONSTRAINT "plugin_invocation_status_check" CHECK (((status IN ('ok', 'failed', 'timeout', 'refused')))),
  CONSTRAINT "plugin_invocation_trigger_check" CHECK (((trigger IN ('ui', 'manual', 'event', 'agent', 'schedule'))))
) STRICT;

CREATE TABLE "plugin_package" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "plugin_key" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "created_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "plugin_package_name_check" CHECK ((((LENGTH(name) >= 1) AND (LENGTH(name) <= 160)))),
  CONSTRAINT "plugin_package_pkey" PRIMARY KEY (id),
  CONSTRAINT "plugin_package_plugin_key_check" CHECK ((((LENGTH(plugin_key) >= 3) AND (LENGTH(plugin_key) <= 255))))
) STRICT;

CREATE TABLE "plugin_package_file" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "version_id" TEXT NOT NULL,
  "path" TEXT NOT NULL,
  "content" BLOB NOT NULL,
  "size_bytes" INTEGER NOT NULL,
  "sha256" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "plugin_package_file_path_check" CHECK ((((LENGTH(path) >= 1) AND (LENGTH(path) <= 1024)))),
  CONSTRAINT "plugin_package_file_pkey" PRIMARY KEY (id),
  CONSTRAINT "plugin_package_file_sha256_check" CHECK (((LENGTH(sha256) = 64))),
  CONSTRAINT "plugin_package_file_size_bytes_check" CHECK (((size_bytes >= 0)))
) STRICT;

CREATE TABLE "plugin_package_version" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "package_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "version" TEXT NOT NULL,
  "manifest" TEXT NOT NULL,
  "digest" TEXT NOT NULL,
  "size_bytes" INTEGER NOT NULL,
  "published_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "plugin_package_version_digest_check" CHECK (((LENGTH(digest) = 64))),
  CONSTRAINT "plugin_package_version_manifest_check" CHECK (((NATIVE_JSON_TYPEOF(manifest) = 'object'))),
  CONSTRAINT "plugin_package_version_pkey" PRIMARY KEY (id),
  CONSTRAINT "plugin_package_version_size_bytes_check" CHECK (((size_bytes >= 0))),
  CONSTRAINT "plugin_package_version_version_check" CHECK ((((LENGTH(version) >= 1) AND (LENGTH(version) <= 64))))
) STRICT;

CREATE TABLE "plugin_secret" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "installation_id" TEXT NOT NULL,
  "key" TEXT NOT NULL,
  "ciphertext" BLOB NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "plugin_secret_ciphertext_check" CHECK (((LENGTH(ciphertext) > 0))),
  CONSTRAINT "plugin_secret_key_check" CHECK ((((LENGTH(key) >= 1) AND (LENGTH(key) <= 128)))),
  CONSTRAINT "plugin_secret_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "plugin_storage" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "installation_id" TEXT NOT NULL,
  "scope_type" TEXT NOT NULL,
  "scope_id" TEXT NOT NULL,
  "key" TEXT NOT NULL,
  "value" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "plugin_storage_key_check" CHECK ((((LENGTH(key) >= 1) AND (LENGTH(key) <= 1024)))),
  CONSTRAINT "plugin_storage_pkey" PRIMARY KEY (id),
  CONSTRAINT "plugin_storage_scope_type_check" CHECK (((scope_type IN ('workspace', 'user')))),
  CONSTRAINT "plugin_storage_value_check" CHECK (((LENGTH(value) <= 102400)))
) STRICT;

CREATE TABLE "project" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "title" TEXT NOT NULL,
  "description" TEXT,
  "icon" TEXT,
  "status" TEXT NOT NULL DEFAULT ('planned'),
  "lead_type" TEXT,
  "lead_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "priority" TEXT NOT NULL DEFAULT ('none'),
  "start_date" TEXT,
  "due_date" TEXT,
  "workflow_id" TEXT,
  "creator_type" TEXT,
  "creator_id" TEXT,
  "visibility" TEXT NOT NULL DEFAULT ('workspace'),
  "archived_at" TEXT,
  "archived_by_type" TEXT,
  "archived_by_id" TEXT,
  "folder_id" TEXT,
  CONSTRAINT "project_lead_type_check" CHECK (((lead_type IN ('member', 'agent')))),
  CONSTRAINT "project_pkey" PRIMARY KEY (id),
  CONSTRAINT "project_priority_check" CHECK (((priority IN ('urgent', 'high', 'medium', 'low', 'none')))),
  CONSTRAINT "project_status_check" CHECK (((status IN ('planned', 'in_progress', 'paused', 'completed', 'cancelled'))))
) STRICT;

CREATE TABLE "project_folder" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "creator_type" TEXT,
  "creator_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "project_folder_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "project_member" (
  "workspace_id" TEXT NOT NULL,
  "project_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "added_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "project_member_pkey" PRIMARY KEY (project_id, user_id)
) STRICT;

CREATE TABLE "project_resource" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "project_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "resource_type" TEXT NOT NULL,
  "resource_ref" TEXT NOT NULL,
  "label" TEXT,
  "position" INTEGER NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "created_by" TEXT,
  CONSTRAINT "project_resource_pkey" PRIMARY KEY (id),
  CONSTRAINT "project_resource_project_id_resource_type_resource_ref_key" UNIQUE (project_id, resource_type, resource_ref)
) STRICT;

CREATE TABLE "project_subscriber" (
  "workspace_id" TEXT NOT NULL,
  "project_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "project_subscriber_pkey" PRIMARY KEY (project_id, user_id)
) STRICT;

CREATE TABLE "quick_action" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "description" TEXT NOT NULL DEFAULT (''),
  "assignee_type" TEXT NOT NULL,
  "assignee_id" TEXT,
  "prompt" TEXT NOT NULL,
  "visibility" TEXT NOT NULL DEFAULT ('public'),
  "status" TEXT NOT NULL DEFAULT ('active'),
  "last_used_at" TEXT,
  "use_count" INTEGER NOT NULL DEFAULT (0),
  "created_by_type" TEXT NOT NULL,
  "created_by_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "quick_action_assignee_type_check" CHECK (((((assignee_type = '') AND (assignee_id IS NULL)) OR ((assignee_type IN ('agent', 'squad')) AND (NOT assignee_id IS NULL))))),
  CONSTRAINT "quick_action_created_by_type_check" CHECK (((created_by_type IN ('member', 'agent')))),
  CONSTRAINT "quick_action_pkey" PRIMARY KEY (id),
  CONSTRAINT "quick_action_status_check" CHECK (((status IN ('active', 'archived')))),
  CONSTRAINT "quick_action_visibility_check" CHECK (((visibility IN ('private', 'public'))))
) STRICT;

CREATE TABLE "remote_app_connection" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "app_slug" TEXT NOT NULL,
  "scope" TEXT NOT NULL,
  "owner_id" TEXT NOT NULL,
  "connected_by" TEXT NOT NULL,
  "oauth_client_id" TEXT NOT NULL,
  "access_token" BLOB,
  "refresh_token" BLOB,
  "expires_at" TEXT,
  "status" TEXT NOT NULL DEFAULT ('active'),
  "connected_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_used_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "workspace_id" TEXT,
  CONSTRAINT "remote_app_connection_pkey" PRIMARY KEY (id),
  CONSTRAINT "remote_app_connection_scope_check" CHECK (((scope IN ('team', 'personal')))),
  CONSTRAINT "remote_app_connection_status_check" CHECK (((status IN ('active', 'expired', 'revoked'))))
) STRICT;

CREATE TABLE "remote_app_oauth_client" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "app_slug" TEXT NOT NULL,
  "redirect_uri" TEXT NOT NULL,
  "authorization_endpoint" TEXT NOT NULL,
  "token_endpoint" TEXT NOT NULL,
  "scope" TEXT NOT NULL DEFAULT (''),
  "client_id" TEXT NOT NULL,
  "client_secret" BLOB,
  "token_endpoint_auth_method" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "remote_app_oauth_client_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "runtime_profile" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "display_name" TEXT NOT NULL,
  "protocol_family" TEXT NOT NULL,
  "command_name" TEXT NOT NULL,
  "description" TEXT,
  "fixed_args" TEXT NOT NULL DEFAULT ('[]'),
  "visibility" TEXT NOT NULL DEFAULT ('workspace'),
  "created_by" TEXT,
  "enabled" INTEGER NOT NULL DEFAULT (TRUE),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "runtime_type" TEXT NOT NULL DEFAULT (''),
  "daemon_id" TEXT,
  CONSTRAINT "runtime_profile_pkey" PRIMARY KEY (id),
  CONSTRAINT "runtime_profile_protocol_family_check" CHECK (((protocol_family IN ('claude', 'codebuddy', 'codex', 'copilot', 'opencode', 'codearts', 'openclaw', 'hermes', 'pi', 'cursor', 'kimi', 'reasonix', 'dsh', 'kiro', 'antigravity', 'qoder', 'qoderclicn', 'traecli', 'deveco', 'grok', 'qwen', 'qwenpaw', 'mcode', 'muse', 'dim', 'zeroclaw', 'devin', 'zcode', 'droid', 'amp')))),
  CONSTRAINT "runtime_profile_visibility_check" CHECK (((visibility IN ('workspace', 'private')))),
  CONSTRAINT "runtime_profile_workspace_id_display_name_key" UNIQUE (workspace_id, display_name)
) STRICT;

CREATE TABLE "runtime_rate_limit" (
  "runtime_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "snapshot" TEXT NOT NULL,
  "observed_at" TEXT NOT NULL,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "runtime_rate_limit_pkey" PRIMARY KEY (runtime_id)
) STRICT;

CREATE TABLE "schema_migrations" (
  "version" TEXT NOT NULL,
  "applied_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "schema_migrations_pkey" PRIMARY KEY (version)
) STRICT;

CREATE TABLE "search_index_change" (
  "entity_type" TEXT NOT NULL,
  "entity_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "change_xid" INTEGER NOT NULL,
  "changed_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "search_index_change_entity_type_check" CHECK (((entity_type IN ('issue', 'comment', 'project')))),
  CONSTRAINT "search_index_change_pkey" PRIMARY KEY (entity_type, entity_id)
) STRICT;

CREATE TABLE "search_index_prune_mark" (
  "singleton" INTEGER NOT NULL DEFAULT (TRUE),
  "pruned_through_xid" INTEGER NOT NULL,
  CONSTRAINT "search_index_prune_mark_pkey" PRIMARY KEY (singleton),
  CONSTRAINT "search_index_prune_mark_singleton_check" CHECK ((singleton))
) STRICT;

CREATE TABLE "seat_capacity_outbox" (
  "workspace_id" TEXT NOT NULL,
  "operation_token" TEXT NOT NULL,
  "action" TEXT NOT NULL,
  "subject_id" TEXT,
  "member_id" TEXT,
  "invitation_id" TEXT,
  "share_link_id" TEXT,
  "user_id" TEXT,
  "expires_at" TEXT,
  "delivered_at" TEXT,
  "attempt_count" INTEGER NOT NULL DEFAULT (0),
  "next_attempt_at" TEXT NOT NULL DEFAULT (native_now()),
  "lease_token" TEXT,
  "last_error" TEXT,
  "dead_lettered_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "seat_capacity_outbox_action_check" CHECK (((action IN ('reserve_invitation', 'consume_invitation', 'claim_share_join', 'confirm', 'release', 'release_member')))),
  CONSTRAINT "seat_capacity_outbox_attempt_count_check" CHECK (((attempt_count >= 0))),
  CONSTRAINT "seat_capacity_outbox_check" CHECK ((((action <> 'reserve_invitation') OR ((NOT invitation_id IS NULL) AND (NOT expires_at IS NULL))))),
  CONSTRAINT "seat_capacity_outbox_check1" CHECK ((((action <> 'consume_invitation') OR ((NOT invitation_id IS NULL) AND (NOT user_id IS NULL))))),
  CONSTRAINT "seat_capacity_outbox_check2" CHECK ((((action <> 'claim_share_join') OR ((NOT share_link_id IS NULL) AND (NOT user_id IS NULL))))),
  CONSTRAINT "seat_capacity_outbox_check3" CHECK ((((action <> 'confirm') OR (NOT member_id IS NULL)))),
  CONSTRAINT "seat_capacity_outbox_check4" CHECK ((((action <> 'release_member') OR (NOT member_id IS NULL)))),
  CONSTRAINT "seat_capacity_outbox_pkey" PRIMARY KEY (operation_token)
) STRICT;

CREATE TABLE "site_counter" (
  "name" TEXT NOT NULL,
  "value" INTEGER NOT NULL DEFAULT (0),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "site_counter_pkey" PRIMARY KEY (name)
) STRICT;

CREATE TABLE "skill" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "description" TEXT NOT NULL DEFAULT (''),
  "content" TEXT NOT NULL DEFAULT (''),
  "config" TEXT NOT NULL DEFAULT ('{}'),
  "created_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "plugin_installation_id" TEXT,
  "revision" INTEGER NOT NULL DEFAULT (1),
  CONSTRAINT "skill_pkey" PRIMARY KEY (id),
  CONSTRAINT "skill_workspace_id_name_key" UNIQUE (workspace_id, name)
) STRICT;

CREATE TABLE "skill_file" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "skill_id" TEXT NOT NULL,
  "path" TEXT NOT NULL,
  "content" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "skill_file_pkey" PRIMARY KEY (id),
  CONSTRAINT "skill_file_skill_id_path_key" UNIQUE (skill_id, path)
) STRICT;

CREATE TABLE "skill_to_label" (
  "skill_id" TEXT NOT NULL,
  "label_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "skill_to_label_pkey" PRIMARY KEY (skill_id, label_id)
) STRICT;

CREATE TABLE "skill_version" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "skill_id" TEXT NOT NULL,
  "version" INTEGER NOT NULL,
  "name" TEXT NOT NULL,
  "description" TEXT NOT NULL DEFAULT (''),
  "content" TEXT NOT NULL DEFAULT (''),
  "files" TEXT NOT NULL DEFAULT ('[]'),
  "content_hash" TEXT NOT NULL,
  "source" TEXT NOT NULL,
  "restored_from_version" INTEGER,
  "created_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "skill_version_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "squad" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "description" TEXT NOT NULL DEFAULT (''),
  "leader_id" TEXT NOT NULL,
  "creator_id" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "archived_at" TEXT,
  "archived_by" TEXT,
  "avatar_url" TEXT,
  "instructions" TEXT NOT NULL DEFAULT (''),
  "handoff_mode" TEXT NOT NULL DEFAULT ('leader'),
  CONSTRAINT "squad_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "squad_member" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "squad_id" TEXT NOT NULL,
  "member_type" TEXT NOT NULL,
  "member_id" TEXT NOT NULL,
  "role" TEXT NOT NULL DEFAULT (''),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "squad_member_member_type_check" CHECK (((member_type IN ('agent', 'member')))),
  CONSTRAINT "squad_member_pkey" PRIMARY KEY (id),
  CONSTRAINT "squad_member_squad_id_member_type_member_id_key" UNIQUE (squad_id, member_type, member_id)
) STRICT;

CREATE TABLE "sys_cron_executions" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "job_name" TEXT NOT NULL,
  "scope_kind" TEXT NOT NULL DEFAULT ('global'),
  "scope_id" TEXT NOT NULL DEFAULT ('global'),
  "plan_time" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "attempt" INTEGER NOT NULL DEFAULT (1),
  "max_attempts" INTEGER NOT NULL DEFAULT (3),
  "next_retry_at" TEXT,
  "runner_id" TEXT,
  "lease_token" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "heartbeat_at" TEXT,
  "stale_after" TEXT,
  "started_at" TEXT,
  "finished_at" TEXT,
  "duration_ms" INTEGER,
  "rows_affected" INTEGER,
  "result" TEXT NOT NULL DEFAULT ('{}'),
  "error_code" TEXT,
  "error_msg" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "chk_sys_cron_attempt" CHECK ((((attempt >= 1) AND (max_attempts >= attempt)))),
  CONSTRAINT "chk_sys_cron_duration" CHECK ((((duration_ms IS NULL) OR (duration_ms >= 0)))),
  CONSTRAINT "chk_sys_cron_status" CHECK (((status IN ('RUNNING', 'SUCCESS', 'FAILED')))),
  CONSTRAINT "sys_cron_executions_pkey" PRIMARY KEY (id),
  CONSTRAINT "uq_sys_cron_execution" UNIQUE (job_name, scope_kind, scope_id, plan_time)
) STRICT;

CREATE TABLE "task_context_receipt" (
  "task_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT,
  "receipt" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "task_context_receipt_pkey" PRIMARY KEY (task_id)
) STRICT;

CREATE TABLE "task_message" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "task_id" TEXT NOT NULL,
  "seq" INTEGER NOT NULL,
  "type" TEXT NOT NULL,
  "tool" TEXT,
  "content" TEXT,
  "input" TEXT,
  "output" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "output_truncated" INTEGER,
  "call_id" TEXT,
  CONSTRAINT "task_message_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "task_supplement" (
  "task_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT NOT NULL,
  "comment_id" TEXT NOT NULL,
  "author_id" TEXT NOT NULL,
  "client_request_id" TEXT NOT NULL,
  "status" TEXT NOT NULL,
  "failure_reason" TEXT,
  "attempt_count" INTEGER NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "delivered_at" TEXT,
  CONSTRAINT "task_supplement_pkey" PRIMARY KEY (comment_id, task_id),
  CONSTRAINT "task_supplement_status_check" CHECK (((status IN ('pending', 'delivering', 'delivered', 'failed'))))
) STRICT;

CREATE TABLE "task_supplement_capability" (
  "task_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "issue_id" TEXT,
  "capability" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now())
) STRICT;

CREATE TABLE "task_token" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "token_hash" TEXT NOT NULL,
  "task_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "expires_at" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "task_token_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "task_usage" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "task_id" TEXT NOT NULL,
  "provider" TEXT NOT NULL DEFAULT (''),
  "model" TEXT NOT NULL,
  "input_tokens" INTEGER NOT NULL DEFAULT (0),
  "output_tokens" INTEGER NOT NULL DEFAULT (0),
  "cache_read_tokens" INTEGER NOT NULL DEFAULT (0),
  "cache_write_tokens" INTEGER NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT DEFAULT (native_now()),
  "cost_usd_ticks" INTEGER,
  "credits_micros" INTEGER,
  CONSTRAINT "task_usage_pkey" PRIMARY KEY (id),
  CONSTRAINT "task_usage_task_id_provider_model_key" UNIQUE (task_id, provider, model)
) STRICT;

CREATE TABLE "task_usage_hourly" (
  "bucket_hour" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "runtime_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "project_id" TEXT,
  "provider" TEXT NOT NULL,
  "model" TEXT NOT NULL,
  "input_tokens" INTEGER NOT NULL DEFAULT (0),
  "output_tokens" INTEGER NOT NULL DEFAULT (0),
  "cache_read_tokens" INTEGER NOT NULL DEFAULT (0),
  "cache_write_tokens" INTEGER NOT NULL DEFAULT (0),
  "task_count" INTEGER NOT NULL DEFAULT (0),
  "event_count" INTEGER NOT NULL DEFAULT (0),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "cost_usd_ticks" INTEGER NOT NULL DEFAULT (0),
  "uncosted_input_tokens" INTEGER,
  "uncosted_output_tokens" INTEGER,
  "uncosted_cache_read_tokens" INTEGER,
  "uncosted_cache_write_tokens" INTEGER,
  "squad_id" TEXT
) STRICT;

CREATE TABLE "task_usage_hourly_dirty" (
  "bucket_hour" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "runtime_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "project_id" TEXT,
  "provider" TEXT NOT NULL,
  "model" TEXT NOT NULL,
  "enqueued_at" TEXT NOT NULL DEFAULT (native_now()),
  "squad_id" TEXT
) STRICT;

CREATE TABLE "task_usage_hourly_rollup_state" (
  "id" INTEGER NOT NULL DEFAULT (1),
  "watermark_at" TEXT NOT NULL DEFAULT (NATIVE_TIMESTAMP('1970-01-01 08:00:00+08')),
  "last_run_started_at" TEXT,
  "last_run_finished_at" TEXT,
  "last_run_rows" INTEGER NOT NULL DEFAULT (0),
  "last_error" TEXT,
  CONSTRAINT "task_usage_hourly_rollup_state_id_check" CHECK (((id = 1))),
  CONSTRAINT "task_usage_hourly_rollup_state_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "theme_store_download" (
  "theme_id" TEXT NOT NULL,
  "downloads" INTEGER NOT NULL DEFAULT (0),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "theme_store_download_pkey" PRIMARY KEY (theme_id)
) STRICT;

CREATE TABLE "user" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "name" TEXT NOT NULL,
  "email" TEXT NOT NULL,
  "avatar_url" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "onboarded_at" TEXT,
  "onboarding_questionnaire" TEXT NOT NULL DEFAULT ('{}'),
  "cloud_waitlist_email" TEXT,
  "cloud_waitlist_reason" TEXT,
  "starter_content_state" TEXT,
  "language" TEXT DEFAULT (CAST(NULL AS TEXT)),
  "profile_description" TEXT NOT NULL DEFAULT (''),
  "timezone" TEXT,
  "whats_new_seen_version" TEXT,
  "star_prompt_shown_count" INTEGER NOT NULL DEFAULT (0),
  "star_prompt_last_shown_at" TEXT,
  "star_prompt_starred_at" TEXT,
  CONSTRAINT "user_email_key" UNIQUE (email),
  CONSTRAINT "user_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "user_composio_connection" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "user_id" TEXT NOT NULL,
  "toolkit_slug" TEXT NOT NULL,
  "auth_config_id" TEXT NOT NULL,
  "connected_account_id" TEXT NOT NULL,
  "composio_user_id" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('active'),
  "connected_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_used_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "workspace_id" TEXT,
  CONSTRAINT "user_composio_connection_pkey" PRIMARY KEY (id),
  CONSTRAINT "user_composio_connection_user_id_connected_account_id_key" UNIQUE (user_id, connected_account_id)
) STRICT;

CREATE TABLE "vcs_commit_status" (
  "connection_id" TEXT NOT NULL,
  "sha" TEXT NOT NULL,
  "context" TEXT NOT NULL,
  "state" TEXT NOT NULL,
  "target_url" TEXT,
  "description" TEXT,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "vcs_commit_status_pkey" PRIMARY KEY (connection_id, sha, context)
) STRICT;

CREATE TABLE "vcs_connection" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "provider" TEXT NOT NULL DEFAULT ('forgejo'),
  "instance_url" TEXT NOT NULL,
  "account_login" TEXT NOT NULL,
  "access_token_encrypted" TEXT NOT NULL,
  "webhook_secret_encrypted" TEXT NOT NULL,
  "connected_by_id" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "vcs_connection_pkey" PRIMARY KEY (id),
  CONSTRAINT "vcs_connection_provider_check" CHECK (((provider IN ('forgejo', 'gitea', 'gitlab')))),
  CONSTRAINT "vcs_connection_workspace_id_instance_url_key" UNIQUE (workspace_id, instance_url)
) STRICT;

CREATE TABLE "vcs_pull_request" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "connection_id" TEXT NOT NULL,
  "provider" TEXT NOT NULL DEFAULT ('forgejo'),
  "repo_owner" TEXT NOT NULL,
  "repo_name" TEXT NOT NULL,
  "pr_number" INTEGER NOT NULL,
  "title" TEXT NOT NULL,
  "state" TEXT NOT NULL,
  "html_url" TEXT NOT NULL,
  "branch" TEXT,
  "head_sha" TEXT NOT NULL DEFAULT (''),
  "author_login" TEXT,
  "author_avatar_url" TEXT,
  "merged_at" TEXT,
  "closed_at" TEXT,
  "pr_created_at" TEXT NOT NULL,
  "pr_updated_at" TEXT NOT NULL,
  "additions" INTEGER NOT NULL DEFAULT (0),
  "deletions" INTEGER NOT NULL DEFAULT (0),
  "changed_files" INTEGER NOT NULL DEFAULT (0),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "vcs_pull_request_connection_id_repo_owner_repo_name_pr_numb_key" UNIQUE (connection_id, repo_owner, repo_name, pr_number),
  CONSTRAINT "vcs_pull_request_pkey" PRIMARY KEY (id),
  CONSTRAINT "vcs_pull_request_provider_check" CHECK (((provider IN ('forgejo', 'gitea', 'gitlab')))),
  CONSTRAINT "vcs_pull_request_state_check" CHECK (((state IN ('open', 'closed', 'merged', 'draft'))))
) STRICT;

CREATE TABLE "verification_code" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "email" TEXT NOT NULL,
  "code" TEXT NOT NULL DEFAULT (''),
  "expires_at" TEXT NOT NULL,
  "used" INTEGER NOT NULL DEFAULT (FALSE),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "attempts" INTEGER NOT NULL DEFAULT (0),
  "code_hash" TEXT NOT NULL DEFAULT (''),
  CONSTRAINT "verification_code_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "verification_code_lockout" (
  "email" TEXT NOT NULL,
  "consecutive_failures" INTEGER NOT NULL DEFAULT (0),
  "locked_until" TEXT,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "verification_code_lockout_consecutive_failures_check" CHECK (((consecutive_failures >= 0)))
) STRICT;

CREATE TABLE "webhook_delivery" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "autopilot_id" TEXT NOT NULL,
  "trigger_id" TEXT NOT NULL,
  "provider" TEXT NOT NULL,
  "event" TEXT NOT NULL DEFAULT ('webhook.received'),
  "dedupe_key" TEXT,
  "dedupe_source" TEXT,
  "signature_status" TEXT NOT NULL DEFAULT ('not_required'),
  "status" TEXT NOT NULL DEFAULT ('queued'),
  "attempt_count" INTEGER NOT NULL DEFAULT (1),
  "selected_headers" TEXT NOT NULL DEFAULT ('{}'),
  "content_type" TEXT,
  "raw_body" BLOB,
  "response_status" INTEGER,
  "response_body" TEXT,
  "autopilot_run_id" TEXT,
  "replayed_from_delivery_id" TEXT,
  "error" TEXT,
  "received_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_attempt_at" TEXT NOT NULL DEFAULT (native_now()),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "available_at" TEXT NOT NULL DEFAULT (native_now()),
  "lease_token" TEXT,
  "lease_expires_at" TEXT,
  "dispatch_attempts" INTEGER NOT NULL DEFAULT (0),
  "reason_code" TEXT,
  "replay_idempotency_key" TEXT,
  CONSTRAINT "webhook_delivery_pkey" PRIMARY KEY (id),
  CONSTRAINT "webhook_delivery_provider_check" CHECK (((provider IN ('generic', 'github')))),
  CONSTRAINT "webhook_delivery_signature_status_check" CHECK (((signature_status IN ('not_required', 'valid', 'invalid', 'missing')))),
  CONSTRAINT "webhook_delivery_status_check" CHECK (((status IN ('queued', 'dispatched', 'rejected', 'ignored', 'failed'))))
) STRICT;

CREATE TABLE "wecom_install_session" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "request_key_hash" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "initiator_user_id" TEXT NOT NULL,
  "scode_encrypted" TEXT,
  "qr_code_url_encrypted" TEXT,
  "status" TEXT NOT NULL DEFAULT ('creating'),
  "poll_after" TEXT NOT NULL DEFAULT (native_now()),
  "expires_at" TEXT,
  "lease_token" TEXT,
  "lease_expires_at" TEXT,
  "installation_id" TEXT,
  "error_reason" TEXT,
  "error_message" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "wecom_install_session_pkey" PRIMARY KEY (id),
  CONSTRAINT "wecom_install_session_status_check" CHECK (((status IN ('creating', 'pending', 'success', 'error'))))
) STRICT;

CREATE TABLE "weixin_account_state" (
  "installation_id" TEXT NOT NULL,
  "bot_id" TEXT NOT NULL,
  "user_id" TEXT NOT NULL,
  "get_updates_buf" TEXT NOT NULL DEFAULT (''),
  "context_token_encrypted" BLOB NOT NULL DEFAULT (X''),
  "context_time_ms" INTEGER NOT NULL DEFAULT (0),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "weixin_account_state_pkey" PRIMARY KEY (installation_id)
) STRICT;

CREATE TABLE "weixin_login_session" (
  "id" TEXT NOT NULL,
  "workspace_id" TEXT NOT NULL,
  "agent_id" TEXT NOT NULL,
  "initiator_user_id" TEXT NOT NULL,
  "state_encrypted" BLOB NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('wait'),
  "installation_id" TEXT,
  "lease_token" TEXT,
  "lease_expires_at" TEXT,
  "expires_at" TEXT NOT NULL,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "weixin_login_session_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "workspace" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "name" TEXT NOT NULL,
  "slug" TEXT NOT NULL,
  "description" TEXT,
  "settings" TEXT NOT NULL DEFAULT ('{}'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "context" TEXT,
  "repos" TEXT NOT NULL DEFAULT ('[]'),
  "issue_prefix" TEXT NOT NULL DEFAULT (''),
  "issue_counter" INTEGER NOT NULL DEFAULT (0),
  "avatar_url" TEXT,
  "attribution_fail_closed" INTEGER NOT NULL DEFAULT (FALSE),
  CONSTRAINT "workspace_pkey" PRIMARY KEY (id),
  CONSTRAINT "workspace_slug_key" UNIQUE (slug)
) STRICT;

CREATE TABLE "workspace_app_setting" (
  "workspace_id" TEXT NOT NULL,
  "catalog_mode" TEXT NOT NULL DEFAULT ('all'),
  "allowed_toolkits" TEXT NOT NULL DEFAULT ('[]'),
  "updated_by" TEXT,
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "workspace_app_setting_catalog_mode_check" CHECK (((catalog_mode IN ('all', 'curated', 'custom')))),
  CONSTRAINT "workspace_app_setting_pkey" PRIMARY KEY (workspace_id)
) STRICT;

CREATE TABLE "workspace_composio_connection" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "toolkit_slug" TEXT NOT NULL,
  "auth_config_id" TEXT NOT NULL,
  "connected_account_id" TEXT NOT NULL,
  "composio_user_id" TEXT NOT NULL,
  "connected_by" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('active'),
  "connected_at" TEXT NOT NULL DEFAULT (native_now()),
  "last_used_at" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "workspace_composio_connection_pkey" PRIMARY KEY (id),
  CONSTRAINT "workspace_composio_connection_status_check" CHECK (((status IN ('active', 'expired', 'revoked'))))
) STRICT;

CREATE TABLE "workspace_invitation" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "inviter_id" TEXT NOT NULL,
  "invitee_email" TEXT NOT NULL,
  "invitee_user_id" TEXT,
  "role" TEXT NOT NULL,
  "status" TEXT NOT NULL DEFAULT ('pending'),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "expires_at" TEXT NOT NULL DEFAULT (native_dateadd(native_now(),604800)),
  "project_ids" TEXT NOT NULL DEFAULT ('[]'),
  CONSTRAINT "workspace_invitation_pkey" PRIMARY KEY (id),
  CONSTRAINT "workspace_invitation_role_check" CHECK (((role IN ('admin', 'member', 'guest')))),
  CONSTRAINT "workspace_invitation_status_check" CHECK (((status IN ('pending', 'accepted', 'declined', 'expired'))))
) STRICT;

CREATE TABLE "workspace_mcp_server" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "name" TEXT NOT NULL,
  "config" TEXT,
  "created_by" TEXT,
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  "updated_at" TEXT NOT NULL DEFAULT (native_now()),
  "config_sealed" BLOB,
  CONSTRAINT "workspace_mcp_server_pkey" PRIMARY KEY (id)
) STRICT;

CREATE TABLE "workspace_share_link" (
  "id" TEXT NOT NULL DEFAULT (gen_random_uuid()),
  "workspace_id" TEXT NOT NULL,
  "code" TEXT NOT NULL,
  "created_by" TEXT NOT NULL,
  "role" TEXT NOT NULL DEFAULT ('member'),
  "expires_at" TEXT,
  "max_uses" INTEGER,
  "use_count" INTEGER NOT NULL DEFAULT (0),
  "is_active" INTEGER NOT NULL DEFAULT (TRUE),
  "created_at" TEXT NOT NULL DEFAULT (native_now()),
  CONSTRAINT "workspace_share_link_pkey" PRIMARY KEY (id),
  CONSTRAINT "workspace_share_link_role_check" CHECK (((role IN ('admin', 'member'))))
) STRICT;

CREATE VIEW "effective_issue_blocker" AS SELECT b.workspace_id, b.issue_id, b.blocker_issue_id, 'manual' AS via FROM issue_blocker AS b UNION ALL SELECT i.workspace_id, i.id AS issue_id, s.id AS blocker_issue_id, 'stage' AS via FROM (issue AS i JOIN issue AS s ON (((s.workspace_id = i.workspace_id) AND (s.parent_issue_id = i.parent_issue_id) AND (s.stage < i.stage)))) WHERE ((NOT i.parent_issue_id IS NULL) AND (NOT (EXISTS(SELECT 1 FROM issue_blocker AS m WHERE ((m.workspace_id = i.workspace_id) AND (m.issue_id = i.id) AND (m.blocker_issue_id = s.id))))));

CREATE INDEX idx_activity_log_issue_keyset ON activity_log(issue_id, created_at DESC, id DESC);

CREATE INDEX idx_activity_log_member_assignee_frequency ON activity_log(workspace_id, actor_id, ((NATIVE_JSON_TEXT(details, JSON_ARRAY('to_type'), 1))), ((NATIVE_JSON_TEXT(details, JSON_ARRAY('to_id'), 1)))) WHERE ((actor_type = 'member') AND (action = 'assignee_changed') AND (NOT (NATIVE_JSON_TEXT(details, JSON_ARRAY('to_type'), 1)) IS NULL) AND (NOT (NATIVE_JSON_TEXT(details, JSON_ARRAY('to_id'), 1)) IS NULL));

CREATE INDEX idx_activity_log_squad_no_action_task ON activity_log(issue_id, actor_id, ((NATIVE_JSON_TEXT(details, JSON_ARRAY('task_id'), 1)))) WHERE ((actor_type = 'agent') AND (action = 'squad_leader_evaluated') AND ((NATIVE_JSON_TEXT(details, JSON_ARRAY('outcome'), 1)) = 'no_action'));

CREATE UNIQUE INDEX agent_system_identity_unique ON agent(workspace_id, owner_id, runtime_id, system_key) WHERE (NOT system_key IS NULL);

CREATE INDEX idx_agent_runtime_id ON agent(runtime_id);

CREATE INDEX idx_agent_workspace ON agent(workspace_id);

CREATE INDEX idx_agent_workspace_id_keyset ON agent(workspace_id, id);

CREATE UNIQUE INDEX idx_agent_app_agent_toolkit ON agent_app(agent_id, toolkit_slug);

CREATE INDEX idx_agent_app_workspace_toolkit ON agent_app(workspace_id, toolkit_slug);

CREATE INDEX agent_invocation_target_agent_id_idx ON agent_invocation_target(agent_id);

CREATE INDEX agent_invocation_target_target_idx ON agent_invocation_target(target_type, target_id);

CREATE INDEX idx_agent_mcp_server_server ON agent_mcp_server(server_id);

CREATE UNIQUE INDEX agent_runtime_workspace_daemon_profile_key ON agent_runtime(workspace_id, daemon_id, profile_id) WHERE (NOT profile_id IS NULL);

CREATE UNIQUE INDEX agent_runtime_workspace_daemon_provider_key ON agent_runtime(workspace_id, daemon_id, provider) WHERE (profile_id IS NULL);

CREATE INDEX idx_agent_runtime_offline_last_seen ON agent_runtime(last_seen_at, id) WHERE (status = 'offline');

CREATE INDEX idx_agent_runtime_online_last_seen ON agent_runtime(last_seen_at) WHERE (status = 'online');

CREATE INDEX idx_agent_runtime_status ON agent_runtime(workspace_id, status);

CREATE INDEX idx_agent_runtime_workspace ON agent_runtime(workspace_id);

CREATE INDEX idx_agent_runtime_workspace_id_keyset ON agent_runtime(workspace_id, id);

CREATE INDEX idx_agent_skill_agent ON agent_skill(agent_id);

CREATE INDEX idx_agent_skill_skill ON agent_skill(skill_id);

CREATE INDEX agent_task_queue_originator_user_id_idx ON agent_task_queue(originator_user_id) WHERE (NOT originator_user_id IS NULL);

CREATE INDEX agent_task_queue_squad_id_idx ON agent_task_queue(squad_id) WHERE (NOT squad_id IS NULL);

CREATE INDEX agent_task_wakeup_active_idx ON agent_task_queue(((NATIVE_JSON_TEXT(context, JSON_ARRAY('wakeup_id'), 1))), ((status IN ('running', 'waiting_local_directory', 'dispatched'))) DESC, created_at DESC, id DESC) WHERE ((NOT (NATIVE_JSON_TEXT(context, JSON_ARRAY('wakeup_id'), 1)) IS NULL) AND (status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory')));

CREATE INDEX agent_task_wakeup_lookup_idx ON agent_task_queue(((NATIVE_JSON_TEXT(context, JSON_ARRAY('wakeup_id'), 1))), created_at DESC) WHERE (NOT (NATIVE_JSON_TEXT(context, JSON_ARRAY('wakeup_id'), 1)) IS NULL);

CREATE INDEX agent_task_wakeup_terminal_idx ON agent_task_queue(((NATIVE_JSON_TEXT(context, JSON_ARRAY('wakeup_id'), 1))), created_at DESC, id DESC) WHERE ((NOT (NATIVE_JSON_TEXT(context, JSON_ARRAY('wakeup_id'), 1)) IS NULL) AND (NOT status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory')));

CREATE INDEX idx_agent_task_queue_agent ON agent_task_queue(agent_id, status);

CREATE INDEX idx_agent_task_queue_agent_id_keyset ON agent_task_queue(agent_id, id);

CREATE INDEX idx_agent_task_queue_agent_terminal_latest ON agent_task_queue(agent_id, completed_at DESC, created_at DESC, id DESC) WHERE (status IN ('completed', 'failed'));

CREATE INDEX idx_agent_task_queue_autopilot_run_created_at ON agent_task_queue(autopilot_run_id, created_at) WHERE (NOT autopilot_run_id IS NULL);

CREATE INDEX idx_agent_task_queue_chat_pending_v3 ON agent_task_queue(chat_session_id, created_at DESC) WHERE ((NOT chat_session_id IS NULL) AND (status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')));

CREATE INDEX idx_agent_task_queue_chat_retired_session ON agent_task_queue(chat_session_id, retired_session_id) WHERE ((NOT chat_session_id IS NULL) AND (NOT retired_session_id IS NULL));

CREATE INDEX idx_agent_task_queue_chat_session ON agent_task_queue(chat_session_id, created_at DESC) WHERE (NOT chat_session_id IS NULL);

CREATE INDEX idx_agent_task_queue_chat_terminal_resume ON agent_task_queue(chat_session_id, session_id, completed_at DESC) WHERE ((NOT chat_session_id IS NULL) AND (status IN ('completed', 'failed', 'cancelled')));

CREATE INDEX idx_agent_task_queue_claim_candidates ON agent_task_queue(runtime_id, priority DESC, created_at) WHERE (status = 'queued');

CREATE INDEX idx_agent_task_queue_deferred_fire ON agent_task_queue(runtime_id, fire_at) WHERE (status = 'deferred');

CREATE INDEX idx_agent_task_queue_delegated_failure_evidence ON agent_task_queue(trigger_evidence_ref_id, created_at DESC, id DESC) WHERE (trigger_evidence_kind = 'delegated_failure');

CREATE INDEX idx_agent_task_queue_dispatched_reclaim_v2 ON agent_task_queue(runtime_id, dispatched_at, priority DESC) WHERE ((status = 'dispatched') AND (started_at IS NULL));

CREATE INDEX idx_agent_task_queue_doc ON agent_task_queue(doc_id, created_at DESC) WHERE (NOT doc_id IS NULL);

CREATE INDEX idx_agent_task_queue_escalation_for ON agent_task_queue(escalation_for_task_id) WHERE (NOT escalation_for_task_id IS NULL);

CREATE INDEX idx_agent_task_queue_history_page ON agent_task_queue(agent_id, created_at DESC, id DESC) WHERE (NOT ((NOT escalation_for_task_id IS NULL) AND (started_at IS NULL) AND (status IN ('deferred', 'cancelled'))));

CREATE INDEX idx_agent_task_queue_issue_id ON agent_task_queue(issue_id);

CREATE INDEX idx_agent_task_queue_issue_id_keyset ON agent_task_queue(issue_id, id);

CREATE INDEX idx_agent_task_queue_parent ON agent_task_queue(parent_task_id);

CREATE INDEX idx_agent_task_queue_pending ON agent_task_queue(agent_id, priority DESC, created_at) WHERE (status IN ('queued', 'dispatched'));

CREATE INDEX idx_agent_task_queue_process_cleanup ON agent_task_queue(agent_id, runtime_id, completed_at DESC, id DESC) WHERE ((failure_reason = 'cleanup_unconfirmed') OR ((status = 'cancelled') AND ((NATIVE_JSON_TEXT(result, JSON_ARRAY('process_cleanup_pending'), 1)) = 'true')));

CREATE INDEX idx_agent_task_queue_queued_created_at ON agent_task_queue(created_at) WHERE (status = 'queued');

CREATE INDEX idx_agent_task_queue_running_started_at ON agent_task_queue(started_at) WHERE (status = 'running');

CREATE INDEX idx_agent_task_queue_runtime_active ON agent_task_queue(runtime_id) WHERE (status IN ('dispatched', 'running', 'waiting_local_directory'));

CREATE INDEX idx_agent_task_queue_runtime_id ON agent_task_queue(runtime_id, id);

CREATE INDEX idx_agent_task_queue_runtime_pending ON agent_task_queue(runtime_id, priority DESC, created_at) WHERE (status IN ('queued', 'dispatched'));

CREATE INDEX idx_agent_task_queue_telemetry_started ON agent_task_queue(started_at) WHERE (NOT started_at IS NULL);

CREATE INDEX idx_agent_task_queue_terminal_completed_at_v2 ON agent_task_queue(completed_at) WHERE (status IN ('completed', 'failed', 'cancelled'));

CREATE INDEX idx_agent_task_queue_trigger_comment_id ON agent_task_queue(trigger_comment_id) WHERE (NOT trigger_comment_id IS NULL);

CREATE UNIQUE INDEX idx_one_pending_task_per_issue_agent_thread ON agent_task_queue(issue_id, agent_id, COALESCE(comment_thread_id, NATIVE_UUID('00000000-0000-0000-0000-000000000000'))) WHERE ((status IN ('queued', 'dispatched')) OR ((status = 'deferred') AND ((NATIVE_JSON_TEXT(context, JSON_ARRAY('channel_issue_media_pending'), 1)) = 'true')));

CREATE INDEX idx_task_chat_finalize_deferred ON agent_task_queue(chat_finalize_deferred_at) WHERE (NOT chat_finalize_deferred_at IS NULL);

CREATE INDEX agent_to_label_label_idx ON agent_to_label(label_id);

CREATE INDEX idx_app_action_request_chat ON app_action_request(chat_session_id, created_at) WHERE (NOT chat_session_id IS NULL);

CREATE INDEX idx_app_action_request_issue ON app_action_request(issue_id, created_at) WHERE (NOT issue_id IS NULL);

CREATE INDEX idx_app_action_request_pending ON app_action_request(expires_at) WHERE (status = 'pending');

CREATE INDEX idx_app_action_request_task ON app_action_request(task_id);

CREATE UNIQUE INDEX idx_app_action_rule_scope ON app_action_rule(workspace_id, toolkit_slug, action_class, COALESCE(owner_user_id, NATIVE_UUID('00000000-0000-0000-0000-000000000000')));

CREATE INDEX idx_app_tool_call_issue ON app_tool_call(issue_id, created_at) WHERE (NOT issue_id IS NULL);

CREATE INDEX idx_app_tool_call_workspace ON app_tool_call(workspace_id, toolkit_slug, created_at DESC);

CREATE INDEX idx_app_tool_call_workspace_metered ON app_tool_call(workspace_id, metered_period_start) WHERE (NOT metered_period_start IS NULL);

CREATE UNIQUE INDEX uq_app_tool_call_quota_period_scope ON app_tool_call_quota_period(workspace_id, period_start, period_end);

CREATE INDEX idx_attachment_chat_message ON attachment(chat_message_id) WHERE (NOT chat_message_id IS NULL);

CREATE INDEX idx_attachment_chat_session ON attachment(chat_session_id) WHERE (NOT chat_session_id IS NULL);

CREATE INDEX idx_attachment_comment ON attachment(comment_id) WHERE (NOT comment_id IS NULL);

CREATE INDEX idx_attachment_issue ON attachment(issue_id) WHERE (NOT issue_id IS NULL);

CREATE INDEX idx_attachment_source_context ON attachment(source_context_id) WHERE (NOT source_context_id IS NULL);

CREATE INDEX idx_attachment_task ON attachment(task_id) WHERE (NOT task_id IS NULL);

CREATE INDEX idx_attachment_workspace_size ON attachment(workspace_id);

CREATE INDEX idx_autopilot_assignee ON autopilot(assignee_id);

CREATE INDEX idx_autopilot_assignee_type_id ON autopilot(assignee_type, assignee_id);

CREATE INDEX idx_autopilot_project ON autopilot(project_id);

CREATE INDEX idx_autopilot_workspace ON autopilot(workspace_id);

CREATE INDEX idx_autopilot_collaborator_user ON autopilot_collaborator(user_type, user_id);

CREATE INDEX idx_autopilot_quota_reservation_state ON autopilot_quota_reservation(state, created_at) WHERE (state = 'reserved');

CREATE UNIQUE INDEX uq_autopilot_quota_reservation_key ON autopilot_quota_reservation(workspace_id, period_start, period_end, idempotency_key) WHERE (state <> 'released');

CREATE INDEX idx_autopilot_rule_version_active ON autopilot_rule_version(workspace_id, autopilot_id, created_at DESC);

CREATE INDEX idx_autopilot_run_autopilot ON autopilot_run(autopilot_id, created_at DESC);

CREATE INDEX idx_autopilot_run_issue ON autopilot_run(issue_id) WHERE (NOT issue_id IS NULL);

CREATE INDEX idx_autopilot_run_squad_id ON autopilot_run(squad_id) WHERE (NOT squad_id IS NULL);

CREATE INDEX idx_autopilot_run_status ON autopilot_run(autopilot_id, status) WHERE (status IN ('issue_created', 'running'));

CREATE INDEX idx_autopilot_run_task_id ON autopilot_run(task_id);

CREATE UNIQUE INDEX uq_autopilot_run_idempotency_key ON autopilot_run(autopilot_id, idempotency_key) WHERE (NOT idempotency_key IS NULL);

CREATE UNIQUE INDEX uq_autopilot_run_quota_reservation ON autopilot_run(quota_reservation_id) WHERE (NOT quota_reservation_id IS NULL);

CREATE UNIQUE INDEX uq_autopilot_run_trigger_planned ON autopilot_run(trigger_id, planned_at) WHERE ((NOT trigger_id IS NULL) AND (NOT planned_at IS NULL));

CREATE UNIQUE INDEX uq_autopilot_run_webhook_delivery ON autopilot_run(webhook_delivery_id) WHERE (NOT webhook_delivery_id IS NULL);

CREATE INDEX idx_autopilot_subscriber_user ON autopilot_subscriber(user_type, user_id);

CREATE INDEX idx_autopilot_trigger_autopilot ON autopilot_trigger(autopilot_id);

CREATE INDEX idx_autopilot_trigger_next_run ON autopilot_trigger(next_run_at) WHERE ((enabled = TRUE) AND (kind = 'schedule'));

CREATE UNIQUE INDEX idx_autopilot_trigger_webhook_token ON autopilot_trigger(webhook_token) WHERE ((kind = 'webhook') AND (NOT webhook_token IS NULL));

CREATE INDEX idx_channel_binding_token_installation ON channel_binding_token(installation_id, expires_at);

CREATE UNIQUE INDEX channel_chat_context_generation_session_revision_idx ON channel_chat_context_generation(chat_session_id, revision);

CREATE UNIQUE INDEX idx_channel_chat_session_binding_active_route ON channel_chat_session_binding(installation_id, channel_chat_id) WHERE (retired_at IS NULL);

CREATE INDEX idx_channel_inbound_audit_installation ON channel_inbound_audit(installation_id, received_at DESC);

CREATE INDEX idx_channel_inbound_audit_reason ON channel_inbound_audit(drop_reason, received_at DESC);

CREATE INDEX idx_channel_inbound_dedup_received ON channel_inbound_message_dedup(received_at);

CREATE INDEX idx_channel_installation_agent ON channel_installation(agent_id);

CREATE INDEX idx_channel_installation_lease ON channel_installation(ws_lease_expires_at) WHERE (status = 'active');

CREATE UNIQUE INDEX idx_channel_installation_type_appid ON channel_installation(channel_type, ((NATIVE_JSON_TEXT(config, JSON_ARRAY('app_id'), 1))));

CREATE INDEX idx_channel_installation_workspace ON channel_installation(workspace_id);

CREATE INDEX idx_channel_media_pending_object_claim ON channel_media_pending_object(state, next_attempt_at);

CREATE INDEX idx_channel_media_pending_object_due ON channel_media_pending_object(next_attempt_at);

CREATE INDEX idx_channel_outbound_card_session ON channel_outbound_card_message(chat_session_id, created_at DESC);

CREATE UNIQUE INDEX idx_channel_outbound_card_task ON channel_outbound_card_message(task_id) WHERE (NOT task_id IS NULL);

CREATE INDEX idx_channel_outbound_message_binding_route ON channel_outbound_message(binding_id, route_revision);

CREATE UNIQUE INDEX idx_channel_outbound_message_id ON channel_outbound_message(installation_id, channel_message_id);

CREATE INDEX idx_channel_reply_delivery_binding ON channel_reply_delivery(binding_id);

CREATE INDEX idx_channel_reply_delivery_installation ON channel_reply_delivery(installation_id);

CREATE UNIQUE INDEX idx_channel_reply_delivery_turn ON channel_reply_delivery(turn_id);

CREATE INDEX idx_channel_task_delivery_binding ON channel_task_delivery(binding_id);

CREATE INDEX idx_channel_task_delivery_installation ON channel_task_delivery(installation_id);

CREATE INDEX channel_typing_reaction_abandoned_idx ON channel_typing_reaction(abandoned_at) WHERE (NOT abandoned_at IS NULL);

CREATE INDEX channel_typing_reaction_expiry_idx ON channel_typing_reaction(created_at, id) WHERE ((cleaned_at IS NULL) AND (abandoned_at IS NULL));

CREATE INDEX channel_typing_reaction_gc_idx ON channel_typing_reaction(cleaned_at) WHERE (NOT cleaned_at IS NULL);

CREATE UNIQUE INDEX channel_typing_reaction_id_idx ON channel_typing_reaction(id);

CREATE UNIQUE INDEX channel_typing_reaction_quota_idx ON channel_typing_reaction(workspace_id, quota_slot) WHERE ((cleaned_at IS NULL) AND (abandoned_at IS NULL));

CREATE INDEX channel_typing_reaction_retry_idx ON channel_typing_reaction(retry_after, chat_session_id) WHERE (cleaned_at IS NULL);

CREATE INDEX idx_channel_user_binding_user ON channel_user_binding(multica_user_id, workspace_id);

CREATE INDEX idx_channel_user_binding_workspace_user ON channel_user_binding(workspace_id, channel_user_id);

CREATE INDEX idx_chat_draft_restore_session ON chat_draft_restore(chat_session_id);

CREATE INDEX idx_chat_draft_restore_task_id ON chat_draft_restore(task_id);

CREATE INDEX idx_chat_message_assistant_task ON chat_message(task_id, created_at DESC) WHERE (role = 'assistant');

CREATE INDEX idx_chat_message_input_owner ON chat_message(task_id, created_at) WHERE (role = 'user');

CREATE INDEX idx_chat_message_session ON chat_message(chat_session_id, created_at);

CREATE INDEX idx_chat_pinned_agent_user_ws ON chat_pinned_agent(workspace_id, user_id, "position");

CREATE INDEX idx_chat_session_agent_id ON chat_session(agent_id);

CREATE INDEX idx_chat_session_creator ON chat_session(creator_id, workspace_id);

CREATE INDEX idx_chat_session_pinned ON chat_session(creator_id, workspace_id, pinned_at DESC) WHERE (NOT pinned_at IS NULL);

CREATE INDEX idx_chat_session_project ON chat_session(project_id) WHERE (NOT project_id IS NULL);

CREATE INDEX idx_chat_session_runtime_id ON chat_session(runtime_id) WHERE (NOT runtime_id IS NULL);

CREATE INDEX idx_chat_session_workspace ON chat_session(workspace_id);

CREATE INDEX idx_chat_submission_receipt_workspace ON chat_submission_receipt(workspace_id);

CREATE UNIQUE INDEX uq_chat_submission_receipt_key ON chat_submission_receipt(chat_session_id, workspace_id, initiator_user_id, actor_type, actor_id, submission_id);

CREATE INDEX idx_chat_task_supplement_task ON chat_task_supplement(task_id, created_at, message_id);

CREATE INDEX idx_chat_task_supplement_workspace ON chat_task_supplement(workspace_id, chat_session_id);

CREATE UNIQUE INDEX uq_chat_task_supplement_message ON chat_task_supplement(message_id);

CREATE INDEX idx_chat_wakeup_due ON chat_wakeup(next_eval_at) WHERE (status = 'active');

CREATE INDEX idx_chat_wakeup_requester ON chat_wakeup(workspace_id, requester_id, created_at DESC);

CREATE INDEX idx_chat_wakeup_session ON chat_wakeup(chat_session_id, created_at DESC);

CREATE INDEX client_usage_daily_activity_client_user_idx ON client_usage_daily(activity_date, client_type, user_id);

CREATE INDEX client_usage_daily_workspace_idx ON client_usage_daily(workspace_id) WHERE (NOT workspace_id IS NULL);

CREATE UNIQUE INDEX cloud_agent_connection_provider_index ON cloud_agent_connection(workspace_id, provider);

CREATE INDEX comment_issue_resolved_at_idx ON comment(issue_id, resolved_at);

CREATE INDEX idx_comment_delegated_failure_unsettled ON comment(created_at, id) WHERE ((author_type = 'system') AND (type = 'progress_update') AND (NOT source_task_id IS NULL) AND (recovery_settled_at IS NULL));

CREATE INDEX idx_comment_issue_keyset ON comment(issue_id, created_at DESC, id DESC);

CREATE INDEX idx_comment_parent_id ON comment(parent_id) WHERE (NOT parent_id IS NULL);

CREATE INDEX idx_comment_workspace ON comment(workspace_id);

CREATE INDEX idx_comment_workspace_issue_parent ON comment(workspace_id, issue_id, parent_id) WHERE (NOT parent_id IS NULL);

CREATE INDEX idx_comment_idempotency_receipt_created ON comment_idempotency_receipt(created_at);

CREATE UNIQUE INDEX uq_comment_idempotency_receipt_key ON comment_idempotency_receipt(workspace_id, actor_type, actor_id, idempotency_key);

CREATE INDEX idx_comment_reaction_comment_id ON comment_reaction(comment_id);

CREATE INDEX idx_contact_sales_inquiry_created ON contact_sales_inquiry(created_at DESC);

CREATE INDEX idx_contact_sales_inquiry_email_created ON contact_sales_inquiry(business_email, created_at DESC);

CREATE UNIQUE INDEX idx_daemon_token_hash ON daemon_token(token_hash);

CREATE INDEX idx_daemon_token_workspace_daemon ON daemon_token(workspace_id, daemon_id);

CREATE UNIQUE INDEX uq_dashboard_range_view_scope ON dashboard_range_view(workspace_id, day, requested_days, returned_days);

CREATE UNIQUE INDEX idx_dingtalk_bot_identity_installation ON dingtalk_bot_identity(installation_id);

CREATE INDEX idx_dingtalk_bot_identity_workspace ON dingtalk_bot_identity(workspace_id);

CREATE UNIQUE INDEX idx_dingtalk_group_presence_installation_conversation ON dingtalk_group_presence(installation_id, conversation_id);

CREATE INDEX idx_dingtalk_group_presence_workspace_activity ON dingtalk_group_presence(workspace_id, last_active_at DESC, installation_id, conversation_id);

CREATE UNIQUE INDEX idx_dingtalk_group_route_id_unique ON dingtalk_group_route(id);

CREATE UNIQUE INDEX idx_dingtalk_group_route_installation_conversation ON dingtalk_group_route(installation_id, conversation_id);

CREATE INDEX idx_dingtalk_group_route_workspace ON dingtalk_group_route(workspace_id);

CREATE INDEX doc_workspace_idx ON doc(workspace_id);

CREATE INDEX doc_comment_doc_idx ON doc_comment(doc_id, created_at);

CREATE INDEX doc_comment_workspace_idx ON doc_comment(workspace_id);

CREATE INDEX doc_folder_workspace_idx ON doc_folder(workspace_id);

CREATE INDEX doc_version_workspace_idx ON doc_version(workspace_id);

CREATE UNIQUE INDEX uq_entitlement_feature_attempt_scope ON entitlement_feature_attempt(workspace_id, feature, day);

CREATE UNIQUE INDEX uq_entitlement_limit_overage_scope ON entitlement_limit_overage(workspace_id, gate, period_start, period_end);

CREATE INDEX idx_feedback_user_created ON feedback(user_id, created_at DESC);

CREATE INDEX idx_github_installation_installation_id ON github_installation(installation_id);

CREATE INDEX idx_github_installation_workspace ON github_installation(workspace_id);

CREATE INDEX idx_github_pending_check_suite_received_at ON github_pending_check_suite(received_at);

CREATE INDEX idx_github_pull_request_head_sha ON github_pull_request(head_sha);

CREATE INDEX idx_github_pull_request_pr_owner_repo ON github_pull_request(pr_number, repo_owner, repo_name);

CREATE INDEX idx_github_pull_request_workspace ON github_pull_request(workspace_id);

CREATE UNIQUE INDEX github_pull_request_check_run_pr_ordinal_idx ON github_pull_request_check_run(pr_id, ordinal);

CREATE INDEX idx_github_pr_check_suite_aggregate ON github_pull_request_check_suite(pr_id, head_sha, app_id, updated_at DESC);

CREATE INDEX idx_inbox_active_by_issue ON inbox_item(workspace_id, recipient_type, recipient_id, issue_id) WHERE (archived = FALSE);

CREATE INDEX idx_inbox_active_shown ON inbox_item(workspace_id, recipient_type, recipient_id, GREATEST(created_at, returned_at) DESC, id DESC) WHERE (archived = FALSE);

CREATE INDEX idx_inbox_item_issue_id ON inbox_item(issue_id);

CREATE INDEX idx_inbox_recipient ON inbox_item(recipient_type, recipient_id, read);

CREATE INDEX idx_inbox_recipient_archived_created ON inbox_item(workspace_id, recipient_type, recipient_id, archived, created_at DESC);

CREATE INDEX idx_issue_assignee ON issue(assignee_type, assignee_id);

CREATE INDEX idx_issue_duplicate_of ON issue(duplicate_of_issue_id) WHERE (NOT duplicate_of_issue_id IS NULL);

CREATE INDEX idx_issue_first_executed_at ON issue(workspace_id, first_executed_at) WHERE (NOT first_executed_at IS NULL);

CREATE INDEX idx_issue_origin ON issue(origin_type, origin_id) WHERE (NOT origin_type IS NULL);

CREATE INDEX idx_issue_parent ON issue(parent_issue_id);

CREATE INDEX idx_issue_project ON issue(project_id);

CREATE INDEX idx_issue_project_status ON issue(project_id, workspace_id, status);

CREATE INDEX idx_issue_status ON issue(workspace_id, status);

CREATE INDEX idx_issue_triage_state ON issue(workspace_id, created_at) WHERE (NOT triage_state IS NULL);

CREATE INDEX idx_issue_workspace ON issue(workspace_id);

CREATE INDEX idx_issue_workspace_assignee ON issue(workspace_id, assignee_type, assignee_id);

CREATE INDEX idx_issue_workspace_id_keyset ON issue(workspace_id, id);

CREATE INDEX idx_issue_workspace_member_creator ON issue(workspace_id, creator_id) WHERE (creator_type = 'member');

CREATE INDEX idx_issue_workspace_parent ON issue(workspace_id, parent_issue_id);

CREATE INDEX idx_issue_workspace_position ON issue(workspace_id, "position", created_at DESC, id DESC);

CREATE INDEX idx_issue_workspace_requester ON issue(workspace_id, requester_user_id) WHERE (NOT requester_user_id IS NULL);

CREATE INDEX idx_issue_workspace_status_position ON issue(workspace_id, status, "position");

CREATE INDEX issue_blocker_reverse ON issue_blocker(workspace_id, blocker_issue_id, issue_id);

CREATE UNIQUE INDEX issue_blocker_unique ON issue_blocker(workspace_id, issue_id, blocker_issue_id);

CREATE UNIQUE INDEX issue_child_event_id_idx ON issue_child_event(id);

CREATE INDEX issue_child_event_pending_idx ON issue_child_event(parent_id, created_at) WHERE (processed_at IS NULL);

CREATE INDEX idx_issue_dependency_depends_on_issue_id ON issue_dependency(depends_on_issue_id);

CREATE INDEX idx_issue_dependency_issue_id ON issue_dependency(issue_id);

CREATE INDEX idx_issue_environment_issue ON issue_environment(issue_id, created_at);

CREATE UNIQUE INDEX uq_issue_environment_task_key ON issue_environment(task_id, local_key);

CREATE INDEX idx_issue_environment_command_issue ON issue_environment_command(issue_id, created_at);

CREATE INDEX idx_issue_environment_command_logs ON issue_environment_command(created_at) WHERE (action = 'logs');

CREATE INDEX idx_issue_environment_command_pending ON issue_environment_command(runtime_id, created_at) WHERE (status = 'pending');

CREATE INDEX idx_issue_environment_config_issue ON issue_environment_config(issue_id, reported_at);

CREATE INDEX issue_label_workspace_type_idx ON issue_label(workspace_id, resource_type);

CREATE UNIQUE INDEX issue_label_workspace_type_name_lower_idx ON issue_label(workspace_id, resource_type, LOWER(name));

CREATE INDEX idx_issue_pr_automation_workspace ON issue_pr_automation(workspace_id);

CREATE INDEX idx_issue_property_workspace ON issue_property(workspace_id);

CREATE UNIQUE INDEX idx_issue_property_ws_name ON issue_property(workspace_id, LOWER(name));

CREATE INDEX idx_issue_pull_request_pr ON issue_pull_request(pull_request_id);

CREATE INDEX idx_issue_pull_request_exclusion_workspace ON issue_pull_request_exclusion(workspace_id);

CREATE INDEX idx_issue_reaction_issue_id ON issue_reaction(issue_id);

CREATE UNIQUE INDEX idx_issue_source_context_id ON issue_source_context(id);

CREATE UNIQUE INDEX idx_issue_source_context_issue ON issue_source_context(issue_id) WHERE ((state = 'attached') AND (NOT issue_id IS NULL));

CREATE UNIQUE INDEX idx_issue_source_context_origin_task ON issue_source_context(origin_task_id) WHERE ((state = 'pending') AND (NOT origin_task_id IS NULL));

CREATE INDEX idx_issue_source_context_object_intent_context ON issue_source_context_object_intent(source_context_id);

CREATE INDEX idx_issue_source_context_object_intent_due ON issue_source_context_object_intent(next_attempt_at) WHERE (state IN ('pending', 'deleting'));

CREATE UNIQUE INDEX idx_issue_source_context_object_intent_key ON issue_source_context_object_intent(storage_key);

CREATE UNIQUE INDEX idx_issue_status_workspace_key ON issue_status(workspace_id, key);

CREATE UNIQUE INDEX idx_issue_status_workspace_name_active ON issue_status(workspace_id, LOWER(name)) WHERE (archived_at IS NULL);

CREATE INDEX idx_issue_subscriber_user ON issue_subscriber(user_type, user_id);

CREATE INDEX issue_to_label_label_idx ON issue_to_label(label_id);

CREATE INDEX idx_issue_vcs_pull_request_pr ON issue_vcs_pull_request(pull_request_id);

CREATE INDEX idx_issue_view_owner ON issue_view(workspace_id, scope_type, scope_id, owner_id);

CREATE INDEX idx_issue_view_shared ON issue_view(workspace_id, scope_type, scope_id) WHERE (visibility = 'workspace');

CREATE INDEX idx_wakeup_event_issue ON issue_wakeup(issue_id) WHERE (enabled AND (kind = 'event'));

CREATE INDEX idx_wakeup_workspace_enabled ON issue_wakeup(workspace_id, issue_id) WHERE enabled;

CREATE INDEX issue_wakeup_due_idx ON issue_wakeup(next_fire_at) WHERE enabled;

CREATE INDEX issue_wakeup_expiry_idx ON issue_wakeup(expires_at) WHERE (enabled AND (NOT expires_at IS NULL));

CREATE UNIQUE INDEX issue_wakeup_id_idx ON issue_wakeup(id);

CREATE INDEX issue_wakeup_issue_idx ON issue_wakeup(issue_id, workspace_id);

CREATE UNIQUE INDEX issue_wakeup_system_rule_idx ON issue_wakeup(issue_id, system_rule) WHERE (NOT system_rule IS NULL);

CREATE INDEX issue_wakeup_workspace_history_idx ON issue_wakeup(workspace_id, created_at DESC, id DESC);

CREATE UNIQUE INDEX issue_wakeup_pending_event_idx ON issue_wakeup_receipt(wakeup_id, revision, coalesce_key) WHERE ((processed_at IS NULL) AND (NOT coalesce_key IS NULL));

CREATE INDEX issue_wakeup_receipt_expiry_idx ON issue_wakeup_receipt(processed_at, id) WHERE (NOT processed_at IS NULL);

CREATE UNIQUE INDEX issue_wakeup_receipt_id_idx ON issue_wakeup_receipt(id);

CREATE UNIQUE INDEX issue_wakeup_receipt_key_idx ON issue_wakeup_receipt(wakeup_id, revision, event_key);

CREATE INDEX issue_wakeup_receipt_pending_idx ON issue_wakeup_receipt(wakeup_id, created_at) WHERE (processed_at IS NULL);

CREATE UNIQUE INDEX idx_issue_workflow_workspace_default ON issue_workflow(workspace_id) WHERE is_default;

CREATE UNIQUE INDEX idx_issue_workflow_workspace_name ON issue_workflow(workspace_id, LOWER(name));

CREATE INDEX idx_lark_binding_token_installation ON lark_binding_token(installation_id, expires_at);

CREATE INDEX idx_lark_inbound_audit_installation ON lark_inbound_audit(installation_id, received_at DESC);

CREATE INDEX idx_lark_inbound_audit_reason ON lark_inbound_audit(drop_reason, received_at DESC);

CREATE INDEX idx_lark_inbound_dedup_received ON lark_inbound_message_dedup(received_at);

CREATE INDEX idx_lark_installation_agent ON lark_installation(agent_id);

CREATE INDEX idx_lark_installation_lease ON lark_installation(ws_lease_expires_at) WHERE (status = 'active');

CREATE INDEX idx_lark_installation_workspace ON lark_installation(workspace_id);

CREATE INDEX idx_lark_outbound_card_session ON lark_outbound_card_message(chat_session_id, created_at DESC);

CREATE UNIQUE INDEX idx_lark_outbound_card_task ON lark_outbound_card_message(task_id) WHERE (NOT task_id IS NULL);

CREATE INDEX idx_lark_user_binding_user ON lark_user_binding(multica_user_id, workspace_id);

CREATE INDEX idx_lark_user_binding_workspace_open ON lark_user_binding(workspace_id, lark_open_id);

CREATE UNIQUE INDEX idx_maintenance_job_active ON maintenance_job(job_type, scope_key) WHERE (status IN ('ready', 'paused'));

CREATE UNIQUE INDEX idx_maintenance_job_id ON maintenance_job(id);

CREATE UNIQUE INDEX idx_maintenance_job_idempotency ON maintenance_job(idempotency_key);

CREATE INDEX idx_member_user_workspace ON member(user_id, workspace_id);

CREATE INDEX idx_member_workspace ON member(workspace_id);

CREATE UNIQUE INDEX idx_pat_token_hash ON personal_access_token(token_hash);

CREATE INDEX idx_pat_user ON personal_access_token(user_id, revoked);

CREATE INDEX idx_pinned_item_user_ws ON pinned_item(workspace_id, user_id, "position");

CREATE INDEX idx_plugin_hook_schedule_enabled ON plugin_hook_schedule(id) WHERE enabled;

CREATE UNIQUE INDEX idx_plugin_hook_schedule_installation_key ON plugin_hook_schedule(installation_id, hook_key);

CREATE INDEX idx_plugin_installation_package_version ON plugin_installation(package_version_id);

CREATE UNIQUE INDEX idx_plugin_installation_workspace_key ON plugin_installation(workspace_id, plugin_key);

CREATE INDEX idx_plugin_invocation_created_at ON plugin_invocation(created_at);

CREATE INDEX idx_plugin_invocation_installation_created ON plugin_invocation(installation_id, created_at DESC);

CREATE UNIQUE INDEX idx_plugin_package_workspace_key ON plugin_package(workspace_id, plugin_key);

CREATE UNIQUE INDEX idx_plugin_package_file_path ON plugin_package_file(version_id, path);

CREATE INDEX idx_plugin_package_version_package ON plugin_package_version(package_id, created_at DESC);

CREATE UNIQUE INDEX idx_plugin_package_version_unique ON plugin_package_version(package_id, version);

CREATE UNIQUE INDEX idx_plugin_secret_installation_key ON plugin_secret(installation_id, key);

CREATE UNIQUE INDEX idx_plugin_storage_scope_key ON plugin_storage(installation_id, scope_type, scope_id, key);

CREATE INDEX idx_project_workspace ON project(workspace_id);

CREATE UNIQUE INDEX uq_project_folder_workspace_name ON project_folder(workspace_id, LOWER(name));

CREATE INDEX idx_project_member_workspace_user ON project_member(workspace_id, user_id);

CREATE INDEX idx_project_resource_project ON project_resource(project_id, "position");

CREATE INDEX idx_project_resource_workspace ON project_resource(workspace_id);

CREATE INDEX idx_project_subscriber_workspace_user ON project_subscriber(workspace_id, user_id);

CREATE INDEX idx_quick_action_workspace_status_usage ON quick_action(workspace_id, status, use_count DESC);

CREATE UNIQUE INDEX uq_remote_app_connection_owner_ws ON remote_app_connection(scope, owner_id, app_slug, workspace_id);

CREATE UNIQUE INDEX uq_remote_app_oauth_client_app_redirect ON remote_app_oauth_client(app_slug, redirect_uri);

CREATE INDEX idx_runtime_profile_workspace ON runtime_profile(workspace_id);

CREATE INDEX idx_search_index_change_changed_at ON search_index_change(changed_at);

CREATE INDEX idx_search_index_change_workspace_xid ON search_index_change(workspace_id, change_xid, entity_type, entity_id);

CREATE INDEX idx_seat_capacity_outbox_due ON seat_capacity_outbox(next_attempt_at, created_at) WHERE (dead_lettered_at IS NULL);

CREATE UNIQUE INDEX idx_seat_capacity_outbox_share_join ON seat_capacity_outbox(workspace_id, share_link_id, user_id) WHERE ((NOT share_link_id IS NULL) AND (NOT user_id IS NULL));

CREATE INDEX idx_skill_workspace ON skill(workspace_id);

CREATE INDEX idx_skill_file_skill ON skill_file(skill_id);

CREATE INDEX skill_to_label_label_idx ON skill_to_label(label_id);

CREATE UNIQUE INDEX idx_skill_version_skill_version ON skill_version(skill_id, version);

CREATE INDEX idx_squad_workspace ON squad(workspace_id);

CREATE INDEX idx_squad_member_entity ON squad_member(member_type, member_id);

CREATE INDEX idx_squad_member_squad ON squad_member(squad_id);

CREATE INDEX idx_sys_cron_exec_failed_recent ON sys_cron_executions(job_name, plan_time DESC) WHERE (status = 'FAILED');

CREATE INDEX idx_sys_cron_exec_finished ON sys_cron_executions(finished_at) WHERE (status IN ('SUCCESS', 'FAILED'));

CREATE INDEX idx_sys_cron_exec_running_stale ON sys_cron_executions(stale_after) WHERE (status = 'RUNNING');

CREATE INDEX idx_task_context_receipt_issue ON task_context_receipt(issue_id) WHERE (NOT issue_id IS NULL);

CREATE INDEX idx_task_context_receipt_workspace ON task_context_receipt(workspace_id);

CREATE INDEX idx_task_message_task_id_seq ON task_message(task_id, seq);

CREATE UNIQUE INDEX task_supplement_task_request_uidx ON task_supplement(task_id, client_request_id);

CREATE UNIQUE INDEX task_supplement_capability_task_uidx ON task_supplement_capability(task_id);

CREATE INDEX idx_task_token_agent_id ON task_token(agent_id);

CREATE UNIQUE INDEX idx_task_token_hash ON task_token(token_hash);

CREATE INDEX idx_task_token_task ON task_token(task_id);

CREATE INDEX idx_task_token_workspace_id ON task_token(workspace_id);

CREATE INDEX idx_task_usage_created_at ON task_usage(created_at);

CREATE INDEX idx_task_usage_created_at_legacy ON task_usage(created_at) WHERE (updated_at IS NULL);

CREATE INDEX idx_task_usage_task_id ON task_usage(task_id);

CREATE INDEX idx_task_usage_updated_at ON task_usage(updated_at);

CREATE INDEX idx_task_usage_hourly_runtime_time ON task_usage_hourly(runtime_id, bucket_hour DESC);

CREATE INDEX idx_task_usage_hourly_workspace_agent_time ON task_usage_hourly(workspace_id, agent_id, bucket_hour DESC);

CREATE INDEX idx_task_usage_hourly_workspace_project_time ON task_usage_hourly(workspace_id, project_id, bucket_hour DESC) WHERE (NOT project_id IS NULL);

CREATE INDEX idx_task_usage_hourly_workspace_squad_time ON task_usage_hourly(workspace_id, squad_id, bucket_hour DESC) WHERE (NOT squad_id IS NULL);

CREATE INDEX idx_task_usage_hourly_workspace_time ON task_usage_hourly(workspace_id, bucket_hour DESC);

CREATE UNIQUE INDEX uq_task_usage_hourly_squad_key_idx ON task_usage_hourly(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model);

CREATE INDEX idx_task_usage_hourly_dirty_enqueued_at ON task_usage_hourly_dirty(enqueued_at);

CREATE UNIQUE INDEX uq_task_usage_hourly_dirty_squad_key_idx ON task_usage_hourly_dirty(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model);

CREATE INDEX idx_user_created_at ON "user"(created_at);

CREATE INDEX user_composio_connection_account_idx ON user_composio_connection(connected_account_id);

CREATE INDEX user_composio_connection_user_status_idx ON user_composio_connection(user_id, status);

CREATE INDEX idx_vcs_commit_status_lookup ON vcs_commit_status(connection_id, sha);

CREATE INDEX idx_vcs_connection_workspace ON vcs_connection(workspace_id);

CREATE INDEX idx_vcs_pull_request_connection ON vcs_pull_request(connection_id);

CREATE INDEX idx_vcs_pull_request_workspace ON vcs_pull_request(workspace_id);

CREATE INDEX idx_verification_code_email ON verification_code(email, used, expires_at);

CREATE UNIQUE INDEX uq_verification_code_lockout_email ON verification_code_lockout(email);

CREATE INDEX idx_webhook_delivery_autopilot ON webhook_delivery(autopilot_id, created_at DESC);

CREATE UNIQUE INDEX idx_webhook_delivery_dedupe ON webhook_delivery(trigger_id, dedupe_key) WHERE ((NOT dedupe_key IS NULL) AND (NOT status IN ('rejected', 'failed')));

CREATE INDEX idx_webhook_delivery_queue ON webhook_delivery(available_at, created_at) WHERE (status = 'queued');

CREATE INDEX idx_webhook_delivery_run ON webhook_delivery(autopilot_run_id) WHERE (NOT autopilot_run_id IS NULL);

CREATE UNIQUE INDEX uq_webhook_delivery_replay_idempotency ON webhook_delivery(replayed_from_delivery_id, replay_idempotency_key) WHERE ((NOT replayed_from_delivery_id IS NULL) AND (NOT replay_idempotency_key IS NULL));

CREATE UNIQUE INDEX idx_wecom_install_session_agent_pending ON wecom_install_session(workspace_id, agent_id) WHERE (status IN ('creating', 'pending'));

CREATE INDEX idx_wecom_install_session_begin_rate ON wecom_install_session(workspace_id, created_at, initiator_user_id);

CREATE INDEX idx_wecom_install_session_due ON wecom_install_session(poll_after, created_at) WHERE (status IN ('creating', 'pending'));

CREATE UNIQUE INDEX idx_wecom_install_session_request ON wecom_install_session(workspace_id, initiator_user_id, request_key_hash);

CREATE INDEX weixin_login_expiry_idx ON weixin_login_session(expires_at);

CREATE UNIQUE INDEX idx_workspace_composio_connection_account ON workspace_composio_connection(workspace_id, connected_account_id);

CREATE INDEX idx_workspace_composio_connection_status ON workspace_composio_connection(workspace_id, status, toolkit_slug);

CREATE INDEX idx_invitation_invitee_email ON workspace_invitation(invitee_email) WHERE (status = 'pending');

CREATE INDEX idx_invitation_invitee_user ON workspace_invitation(invitee_user_id) WHERE (status = 'pending');

CREATE UNIQUE INDEX idx_invitation_unique_pending ON workspace_invitation(workspace_id, invitee_email) WHERE (status = 'pending');

CREATE UNIQUE INDEX idx_workspace_mcp_server_workspace_name ON workspace_mcp_server(workspace_id, name);

CREATE UNIQUE INDEX workspace_share_link_active_ws_uidx ON workspace_share_link(workspace_id) WHERE (is_active = TRUE);

CREATE UNIQUE INDEX workspace_share_link_code_uidx ON workspace_share_link(code);

CREATE TRIGGER "_native_data_encryption_key_no_update_delete_update" BEFORE UPDATE ON "data_encryption_key" BEGIN
SELECT RAISE(ABORT, 'native-pg:P0001::data_encryption_key is append-only: keys are never updated or deleted');
END;

CREATE TRIGGER "_native_data_encryption_key_no_update_delete_delete" BEFORE DELETE ON "data_encryption_key" BEGIN
SELECT RAISE(ABORT, 'native-pg:P0001::data_encryption_key is append-only: keys are never updated or deleted');
END;

CREATE TRIGGER "_native_agent_task_comment_thread_insert" AFTER INSERT ON "agent_task_queue" WHEN NEW.comment_thread_id IS DISTINCT FROM COALESCE(NATIVE_UUID(NULLIF(NATIVE_JSON_TEXT(NEW.context, JSON_ARRAY('wakeup_id'), 1), '')), (SELECT (WITH RECURSIVE ancestors AS (SELECT c.id, c.parent_id, c.issue_id, ',' || c.id || ',' AS path FROM comment AS c WHERE c.id = comment_id UNION ALL SELECT p.id, p.parent_id, p.issue_id, a.path || p.id || ',' FROM ancestors AS a JOIN comment AS p ON p.id = a.parent_id AND p.issue_id = a.issue_id WHERE INSTR(a.path, ',' || p.id || ',') = 0) SELECT COALESCE((SELECT id FROM ancestors ORDER BY LENGTH(path) DESC NULLS FIRST LIMIT 1), comment_id)) FROM (SELECT NEW.trigger_comment_id AS comment_id) AS __native_function_args)) BEGIN
UPDATE agent_task_queue SET comment_thread_id = COALESCE(NATIVE_UUID(NULLIF(NATIVE_JSON_TEXT(NEW.context, JSON_ARRAY('wakeup_id'), 1), '')), (SELECT (WITH RECURSIVE ancestors AS (SELECT c.id, c.parent_id, c.issue_id, ',' || c.id || ',' AS path FROM comment AS c WHERE c.id = comment_id UNION ALL SELECT p.id, p.parent_id, p.issue_id, a.path || p.id || ',' FROM ancestors AS a JOIN comment AS p ON p.id = a.parent_id AND p.issue_id = a.issue_id WHERE INSTR(a.path, ',' || p.id || ',') = 0) SELECT COALESCE((SELECT id FROM ancestors ORDER BY LENGTH(path) DESC NULLS FIRST LIMIT 1), comment_id)) FROM (SELECT NEW.trigger_comment_id AS comment_id) AS __native_function_args)) WHERE id = NEW.id;
END;

CREATE TRIGGER "_native_agent_task_comment_thread_update" AFTER UPDATE OF trigger_comment_id ON "agent_task_queue" WHEN NEW.comment_thread_id IS DISTINCT FROM COALESCE(NATIVE_UUID(NULLIF(NATIVE_JSON_TEXT(NEW.context, JSON_ARRAY('wakeup_id'), 1), '')), (SELECT (WITH RECURSIVE ancestors AS (SELECT c.id, c.parent_id, c.issue_id, ',' || c.id || ',' AS path FROM comment AS c WHERE c.id = comment_id UNION ALL SELECT p.id, p.parent_id, p.issue_id, a.path || p.id || ',' FROM ancestors AS a JOIN comment AS p ON p.id = a.parent_id AND p.issue_id = a.issue_id WHERE INSTR(a.path, ',' || p.id || ',') = 0) SELECT COALESCE((SELECT id FROM ancestors ORDER BY LENGTH(path) DESC NULLS FIRST LIMIT 1), comment_id)) FROM (SELECT NEW.trigger_comment_id AS comment_id) AS __native_function_args)) BEGIN
UPDATE agent_task_queue SET comment_thread_id = COALESCE(NATIVE_UUID(NULLIF(NATIVE_JSON_TEXT(NEW.context, JSON_ARRAY('wakeup_id'), 1), '')), (SELECT (WITH RECURSIVE ancestors AS (SELECT c.id, c.parent_id, c.issue_id, ',' || c.id || ',' AS path FROM comment AS c WHERE c.id = comment_id UNION ALL SELECT p.id, p.parent_id, p.issue_id, a.path || p.id || ',' FROM ancestors AS a JOIN comment AS p ON p.id = a.parent_id AND p.issue_id = a.issue_id WHERE INSTR(a.path, ',' || p.id || ',') = 0) SELECT COALESCE((SELECT id FROM ancestors ORDER BY LENGTH(path) DESC NULLS FIRST LIMIT 1), comment_id)) FROM (SELECT NEW.trigger_comment_id AS comment_id) AS __native_function_args)) WHERE id = NEW.id;
END;

CREATE TRIGGER "_native_trg_clear_runtime_mcp_overlay_update" AFTER UPDATE OF status ON "agent_task_queue" WHEN NEW.status IN ('completed', 'failed', 'cancelled') AND OLD.status IS DISTINCT FROM NEW.status AND (NOT NEW.runtime_mcp_overlay IS NULL OR NOT NEW.runtime_connected_apps IS NULL) BEGIN
UPDATE agent_task_queue SET runtime_mcp_overlay = NULL, runtime_connected_apps = NULL WHERE id = NEW.id;
END;

CREATE TRIGGER "_native_trg_enforce_channel_message_task_context_revision_update" BEFORE UPDATE OF task_id ON "chat_message" WHEN OLD.task_id IS NULL AND NOT NEW.task_id IS NULL AND NEW.role = 'user' AND EXISTS(SELECT 1 FROM agent_task_queue AS task WHERE task.id = NEW.task_id AND COALESCE(NEW.channel_context_revision, 1) <> COALESCE(task.channel_context_revision, 1)) BEGIN
SELECT RAISE(IGNORE);
END;

CREATE TRIGGER "_native_trg_comment_search_index_change_insert" AFTER INSERT ON "comment" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('comment', NEW.id, NEW.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_trg_comment_search_index_change_delete" AFTER DELETE ON "comment" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('comment', OLD.id, OLD.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_trg_comment_update_search_index_change_update" AFTER UPDATE OF content,deleted_at,issue_id,created_at ON "comment" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('comment', NEW.id, NEW.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_trg_issue_search_index_change_insert" AFTER INSERT ON "issue" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('issue', NEW.id, NEW.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_trg_issue_search_index_change_delete" AFTER DELETE ON "issue" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('issue', OLD.id, OLD.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_trg_issue_search_index_change_update" AFTER UPDATE ON "issue" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('issue', NEW.id, NEW.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_trg_project_search_index_change_insert" AFTER INSERT ON "project" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('project', NEW.id, NEW.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_trg_project_search_index_change_delete" AFTER DELETE ON "project" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('project', OLD.id, OLD.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_trg_project_search_index_change_update" AFTER UPDATE ON "project" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at) VALUES ('project', NEW.id, NEW.workspace_id, (SELECT sequence FROM _native_transaction WHERE id = 1), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(entity_type, entity_id) DO UPDATE SET workspace_id = excluded.workspace_id, change_xid = excluded.change_xid, changed_at = excluded.changed_at;
END;

CREATE TRIGGER "_native_guard_issue_wakeup_capacity_insert" BEFORE INSERT ON "issue_wakeup" WHEN NEW.enabled AND NEW.system_rule IS NULL BEGIN
SELECT RAISE(ABORT, 'native-pg:23514:issue_wakeup_active_limit:An issue can have at most 32 enabled wakeups') WHERE (SELECT COUNT(*) FROM issue_wakeup WHERE workspace_id = NEW.workspace_id AND issue_id = NEW.issue_id AND enabled AND system_rule IS NULL AND id <> NEW.id) >= 32;
SELECT RAISE(ABORT, 'native-pg:23514:issue_wakeup_active_limit:A workspace can have at most 1000 enabled wakeups') WHERE (SELECT COUNT(*) FROM issue_wakeup WHERE workspace_id = NEW.workspace_id AND enabled AND system_rule IS NULL AND id <> NEW.id) >= 1000;
END;

CREATE TRIGGER "_native_guard_issue_wakeup_capacity_update" BEFORE UPDATE OF enabled,issue_id,workspace_id ON "issue_wakeup" WHEN NEW.enabled AND NEW.system_rule IS NULL AND NOT (OLD.enabled AND OLD.issue_id = NEW.issue_id AND OLD.workspace_id = NEW.workspace_id) BEGIN
SELECT RAISE(ABORT, 'native-pg:23514:issue_wakeup_active_limit:An issue can have at most 32 enabled wakeups') WHERE (SELECT COUNT(*) FROM issue_wakeup WHERE workspace_id = NEW.workspace_id AND issue_id = NEW.issue_id AND enabled AND system_rule IS NULL AND id <> NEW.id) >= 32;
SELECT RAISE(ABORT, 'native-pg:23514:issue_wakeup_active_limit:A workspace can have at most 1000 enabled wakeups') WHERE (SELECT COUNT(*) FROM issue_wakeup WHERE workspace_id = NEW.workspace_id AND enabled AND system_rule IS NULL AND id <> NEW.id) >= 1000;
END;

CREATE TRIGGER "_native_issue_child_event_insert_insert" AFTER INSERT ON "issue" WHEN NOT NEW.parent_issue_id IS NULL BEGIN
INSERT INTO issue_child_event (workspace_id, parent_id, child_id, kind, source_task_id) SELECT NEW.workspace_id, NEW.parent_issue_id, NEW.id, 'attached', NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) WHERE TRUE;
END;

CREATE TRIGGER "_native_issue_child_event_update_update" AFTER UPDATE OF status,parent_issue_id,stage ON "issue" BEGIN
INSERT INTO issue_child_event (workspace_id, parent_id, child_id, kind, source_task_id) SELECT OLD.workspace_id, OLD.parent_issue_id, OLD.id, 'detached', NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) WHERE OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id AND NOT OLD.parent_issue_id IS NULL;
INSERT INTO issue_child_event (workspace_id, parent_id, child_id, kind, source_task_id) SELECT NEW.workspace_id, NEW.parent_issue_id, NEW.id, 'attached', NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) WHERE OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id AND NOT NEW.parent_issue_id IS NULL;
INSERT INTO issue_child_event (workspace_id, parent_id, child_id, kind, source_task_id) SELECT NEW.workspace_id, NEW.parent_issue_id, NEW.id, 'closed', NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) WHERE OLD.parent_issue_id IS NOT DISTINCT FROM NEW.parent_issue_id AND NOT NEW.parent_issue_id IS NULL AND OLD.status IS DISTINCT FROM NEW.status AND (NEW.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = NEW.workspace_id AND s.key = NEW.status AND s.category IN ('done', 'closed'))) AND NOT (OLD.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = OLD.workspace_id AND s.key = OLD.status AND s.category IN ('done', 'closed')));
INSERT INTO issue_child_event (workspace_id, parent_id, child_id, kind, source_task_id) SELECT NEW.workspace_id, NEW.parent_issue_id, NEW.id, 'reopened', NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) WHERE OLD.parent_issue_id IS NOT DISTINCT FROM NEW.parent_issue_id AND NOT NEW.parent_issue_id IS NULL AND OLD.status IS DISTINCT FROM NEW.status AND (OLD.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = OLD.workspace_id AND s.key = OLD.status AND s.category IN ('done', 'closed'))) AND NOT (NEW.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = NEW.workspace_id AND s.key = NEW.status AND s.category IN ('done', 'closed')));
INSERT INTO issue_child_event (workspace_id, parent_id, child_id, kind, source_task_id) SELECT NEW.workspace_id, NEW.parent_issue_id, NEW.id, 'restaged', NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) WHERE OLD.parent_issue_id IS NOT DISTINCT FROM NEW.parent_issue_id AND NOT NEW.parent_issue_id IS NULL AND OLD.stage IS DISTINCT FROM NEW.stage;
END;

CREATE TRIGGER "_native_issue_child_event_delete_delete" AFTER DELETE ON "issue" WHEN NOT OLD.parent_issue_id IS NULL AND EXISTS(SELECT 1 FROM issue WHERE id = OLD.parent_issue_id AND workspace_id = OLD.workspace_id) BEGIN
INSERT INTO issue_child_event (workspace_id, parent_id, child_id, kind, source_task_id) SELECT OLD.workspace_id, OLD.parent_issue_id, OLD.id, 'detached', NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) WHERE TRUE;
UPDATE issue_wakeup SET next_fire_at = NATIVE_NOW() WHERE system_rule = 'blockers_done' AND EXISTS(SELECT 1 FROM (SELECT workspace_id, id FROM issue WHERE workspace_id = OLD.workspace_id AND parent_issue_id = OLD.parent_issue_id AND NOT stage IS NULL) AS nt WHERE nt.workspace_id = issue_wakeup.workspace_id AND nt.id = issue_wakeup.issue_id AND NOT (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT nt.workspace_id AS ws, nt.id AS target) AS __native_function_args));
INSERT INTO issue_wakeup (id, workspace_id, issue_id, instruction, kind, mode, event_types, timezone, condition, condition_state, enabled, system_rule, next_fire_at) SELECT gen_random_uuid(), __native_target.workspace_id, __native_target.id, '', 'event', 'continuous', JSON_ARRAY('issue.status_changed'), 'UTC', JSON_OBJECT('type', 'blockers_done', 'blockers', JSON((SELECT JSON_GROUP_ARRAY(JSON(JSON_OBJECT('id', i.id, 'identifier', w.issue_prefix || '-' || i.number, 'title', i.title, 'status', i.status, 'via', b.via, 'project_id', i.project_id, 'private', JSON(CASE WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') IS NULL THEN NULL WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') THEN 'true' ELSE 'false' END)))) FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = __native_target.workspace_id JOIN workspace AS w ON w.id = __native_target.workspace_id WHERE b.workspace_id = __native_target.workspace_id AND b.issue_id = __native_target.id))), '', TRUE, 'blockers_done', NATIVE_NOW() FROM (SELECT workspace_id, id FROM issue WHERE workspace_id = OLD.workspace_id AND parent_issue_id = OLD.parent_issue_id AND NOT stage IS NULL) AS __native_target WHERE (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT __native_target.workspace_id AS ws, __native_target.id AS target) AS __native_function_args) ON CONFLICT(issue_id, system_rule) WHERE NOT system_rule IS NULL DO UPDATE SET condition = excluded.condition, condition_state = '', next_fire_at = NATIVE_NOW();
END;

CREATE TRIGGER "_native_issue_stage_blockers_insert" AFTER INSERT ON "issue" WHEN NOT NEW.parent_issue_id IS NULL BEGIN
SELECT RAISE(ABORT, 'native-pg:23514:issue_blocker_cycle:Blockers cannot form a cycle (including stages)') WHERE EXISTS(WITH RECURSIVE chain(id) AS (SELECT blocker_issue_id FROM effective_issue_blocker WHERE workspace_id = NEW.workspace_id AND issue_id = NEW.id UNION SELECT b.blocker_issue_id FROM effective_issue_blocker AS b JOIN chain AS c ON b.issue_id = c.id WHERE b.workspace_id = NEW.workspace_id) SELECT 1 FROM chain WHERE id = NEW.id);
SELECT RAISE(ABORT, 'native-pg:23514:issue_blocker_ancestor:Parent and child issues cannot block each other') WHERE EXISTS(WITH RECURSIVE ancestors(id) AS (SELECT NEW.id UNION SELECT i.parent_issue_id FROM issue AS i JOIN ancestors AS a ON i.id = a.id WHERE i.workspace_id = NEW.workspace_id AND NOT i.parent_issue_id IS NULL), descendants(id) AS (SELECT NEW.id UNION SELECT i.id FROM issue AS i JOIN descendants AS d ON i.parent_issue_id = d.id WHERE i.workspace_id = NEW.workspace_id) SELECT 1 FROM issue_blocker AS b JOIN ancestors AS a ON a.id = b.issue_id JOIN descendants AS d ON d.id = b.blocker_issue_id WHERE b.workspace_id = NEW.workspace_id UNION ALL SELECT 1 FROM issue_blocker AS b JOIN ancestors AS a ON a.id = b.blocker_issue_id JOIN descendants AS d ON d.id = b.issue_id WHERE b.workspace_id = NEW.workspace_id);
UPDATE issue_wakeup SET next_fire_at = NATIVE_NOW() WHERE system_rule = 'blockers_done' AND EXISTS(SELECT 1 FROM (SELECT NEW.workspace_id AS workspace_id, NEW.id AS id UNION SELECT workspace_id, issue_id FROM issue_blocker WHERE workspace_id = NEW.workspace_id AND blocker_issue_id = NEW.id UNION SELECT workspace_id, id FROM issue WHERE workspace_id = NEW.workspace_id AND NOT stage IS NULL AND (parent_issue_id = NEW.parent_issue_id OR parent_issue_id = NULL)) AS nt WHERE nt.workspace_id = issue_wakeup.workspace_id AND nt.id = issue_wakeup.issue_id AND NOT (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT nt.workspace_id AS ws, nt.id AS target) AS __native_function_args));
INSERT INTO issue_wakeup (id, workspace_id, issue_id, instruction, kind, mode, event_types, timezone, condition, condition_state, enabled, system_rule, next_fire_at) SELECT gen_random_uuid(), __native_target.workspace_id, __native_target.id, '', 'event', 'continuous', JSON_ARRAY('issue.status_changed'), 'UTC', JSON_OBJECT('type', 'blockers_done', 'blockers', JSON((SELECT JSON_GROUP_ARRAY(JSON(JSON_OBJECT('id', i.id, 'identifier', w.issue_prefix || '-' || i.number, 'title', i.title, 'status', i.status, 'via', b.via, 'project_id', i.project_id, 'private', JSON(CASE WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') IS NULL THEN NULL WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') THEN 'true' ELSE 'false' END)))) FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = __native_target.workspace_id JOIN workspace AS w ON w.id = __native_target.workspace_id WHERE b.workspace_id = __native_target.workspace_id AND b.issue_id = __native_target.id))), '', TRUE, 'blockers_done', NATIVE_NOW() FROM (SELECT NEW.workspace_id AS workspace_id, NEW.id AS id UNION SELECT workspace_id, issue_id FROM issue_blocker WHERE workspace_id = NEW.workspace_id AND blocker_issue_id = NEW.id UNION SELECT workspace_id, id FROM issue WHERE workspace_id = NEW.workspace_id AND NOT stage IS NULL AND (parent_issue_id = NEW.parent_issue_id OR parent_issue_id = NULL)) AS __native_target WHERE (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT __native_target.workspace_id AS ws, __native_target.id AS target) AS __native_function_args) ON CONFLICT(issue_id, system_rule) WHERE NOT system_rule IS NULL DO UPDATE SET condition = excluded.condition, condition_state = '', next_fire_at = NATIVE_NOW();
END;

CREATE TRIGGER "_native_issue_stage_blockers_update" AFTER UPDATE OF status,parent_issue_id,stage ON "issue" WHEN OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id OR OLD.stage IS DISTINCT FROM NEW.stage OR OLD.status IS DISTINCT FROM NEW.status BEGIN
SELECT RAISE(ABORT, 'native-pg:23514:issue_blocker_cycle:Blockers cannot form a cycle (including stages)') WHERE EXISTS(WITH RECURSIVE chain(id) AS (SELECT blocker_issue_id FROM effective_issue_blocker WHERE workspace_id = NEW.workspace_id AND issue_id = NEW.id UNION SELECT b.blocker_issue_id FROM effective_issue_blocker AS b JOIN chain AS c ON b.issue_id = c.id WHERE b.workspace_id = NEW.workspace_id) SELECT 1 FROM chain WHERE id = NEW.id);
SELECT RAISE(ABORT, 'native-pg:23514:issue_blocker_ancestor:Parent and child issues cannot block each other') WHERE EXISTS(WITH RECURSIVE ancestors(id) AS (SELECT NEW.id UNION SELECT i.parent_issue_id FROM issue AS i JOIN ancestors AS a ON i.id = a.id WHERE i.workspace_id = NEW.workspace_id AND NOT i.parent_issue_id IS NULL), descendants(id) AS (SELECT NEW.id UNION SELECT i.id FROM issue AS i JOIN descendants AS d ON i.parent_issue_id = d.id WHERE i.workspace_id = NEW.workspace_id) SELECT 1 FROM issue_blocker AS b JOIN ancestors AS a ON a.id = b.issue_id JOIN descendants AS d ON d.id = b.blocker_issue_id WHERE b.workspace_id = NEW.workspace_id UNION ALL SELECT 1 FROM issue_blocker AS b JOIN ancestors AS a ON a.id = b.blocker_issue_id JOIN descendants AS d ON d.id = b.issue_id WHERE b.workspace_id = NEW.workspace_id);
UPDATE issue_wakeup SET next_fire_at = NATIVE_NOW() WHERE system_rule = 'blockers_done' AND EXISTS(SELECT 1 FROM (SELECT NEW.workspace_id AS workspace_id, NEW.id AS id UNION SELECT workspace_id, issue_id FROM issue_blocker WHERE workspace_id = NEW.workspace_id AND blocker_issue_id = NEW.id UNION SELECT workspace_id, id FROM issue WHERE workspace_id = NEW.workspace_id AND NOT stage IS NULL AND (parent_issue_id = NEW.parent_issue_id OR parent_issue_id = OLD.parent_issue_id)) AS nt WHERE nt.workspace_id = issue_wakeup.workspace_id AND nt.id = issue_wakeup.issue_id AND NOT (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT nt.workspace_id AS ws, nt.id AS target) AS __native_function_args));
INSERT INTO issue_wakeup (id, workspace_id, issue_id, instruction, kind, mode, event_types, timezone, condition, condition_state, enabled, system_rule, next_fire_at) SELECT gen_random_uuid(), __native_target.workspace_id, __native_target.id, '', 'event', 'continuous', JSON_ARRAY('issue.status_changed'), 'UTC', JSON_OBJECT('type', 'blockers_done', 'blockers', JSON((SELECT JSON_GROUP_ARRAY(JSON(JSON_OBJECT('id', i.id, 'identifier', w.issue_prefix || '-' || i.number, 'title', i.title, 'status', i.status, 'via', b.via, 'project_id', i.project_id, 'private', JSON(CASE WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') IS NULL THEN NULL WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') THEN 'true' ELSE 'false' END)))) FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = __native_target.workspace_id JOIN workspace AS w ON w.id = __native_target.workspace_id WHERE b.workspace_id = __native_target.workspace_id AND b.issue_id = __native_target.id))), '', TRUE, 'blockers_done', NATIVE_NOW() FROM (SELECT NEW.workspace_id AS workspace_id, NEW.id AS id UNION SELECT workspace_id, issue_id FROM issue_blocker WHERE workspace_id = NEW.workspace_id AND blocker_issue_id = NEW.id UNION SELECT workspace_id, id FROM issue WHERE workspace_id = NEW.workspace_id AND NOT stage IS NULL AND (parent_issue_id = NEW.parent_issue_id OR parent_issue_id = OLD.parent_issue_id)) AS __native_target WHERE (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT __native_target.workspace_id AS ws, __native_target.id AS target) AS __native_function_args) ON CONFLICT(issue_id, system_rule) WHERE NOT system_rule IS NULL DO UPDATE SET condition = excluded.condition, condition_state = '', next_fire_at = NATIVE_NOW();
END;

CREATE TRIGGER "_native_issue_blocker_change_insert" AFTER INSERT ON "issue_blocker" BEGIN
SELECT RAISE(ABORT, 'native-pg:23514:issue_blocker_cycle:Blockers cannot form a cycle (including stages)') WHERE EXISTS(WITH RECURSIVE chain(id) AS (SELECT blocker_issue_id FROM effective_issue_blocker WHERE workspace_id = NEW.workspace_id AND issue_id = NEW.issue_id UNION SELECT b.blocker_issue_id FROM effective_issue_blocker AS b JOIN chain AS c ON b.issue_id = c.id WHERE b.workspace_id = NEW.workspace_id) SELECT 1 FROM chain WHERE id = NEW.issue_id);
SELECT RAISE(ABORT, 'native-pg:23514:issue_blocker_ancestor:Parent and child issues cannot block each other') WHERE EXISTS(WITH RECURSIVE ancestors(id) AS (SELECT NEW.issue_id UNION SELECT i.parent_issue_id FROM issue AS i JOIN ancestors AS a ON i.id = a.id WHERE i.workspace_id = NEW.workspace_id AND NOT i.parent_issue_id IS NULL), descendants(id) AS (SELECT NEW.issue_id UNION SELECT i.id FROM issue AS i JOIN descendants AS d ON i.parent_issue_id = d.id WHERE i.workspace_id = NEW.workspace_id) SELECT 1 FROM issue_blocker AS b JOIN ancestors AS a ON a.id = b.issue_id JOIN descendants AS d ON d.id = b.blocker_issue_id WHERE b.workspace_id = NEW.workspace_id UNION ALL SELECT 1 FROM issue_blocker AS b JOIN ancestors AS a ON a.id = b.blocker_issue_id JOIN descendants AS d ON d.id = b.issue_id WHERE b.workspace_id = NEW.workspace_id);
UPDATE issue_wakeup SET next_fire_at = NATIVE_NOW() WHERE workspace_id = NEW.workspace_id AND issue_id = NEW.issue_id AND system_rule = 'blockers_done' AND NOT (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT NEW.workspace_id AS ws, NEW.issue_id AS target) AS __native_function_args);
INSERT INTO issue_wakeup (id, workspace_id, issue_id, instruction, kind, mode, event_types, timezone, condition, condition_state, enabled, system_rule, next_fire_at) SELECT gen_random_uuid(), NEW.workspace_id, NEW.issue_id, '', 'event', 'continuous', JSON_ARRAY('issue.status_changed'), 'UTC', JSON_OBJECT('type', 'blockers_done', 'blockers', JSON((SELECT JSON_GROUP_ARRAY(JSON(JSON_OBJECT('id', i.id, 'identifier', w.issue_prefix || '-' || i.number, 'title', i.title, 'status', i.status, 'via', b.via, 'project_id', i.project_id, 'private', JSON(CASE WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') IS NULL THEN NULL WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') THEN 'true' ELSE 'false' END)))) FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = NEW.workspace_id JOIN workspace AS w ON w.id = NEW.workspace_id WHERE b.workspace_id = NEW.workspace_id AND b.issue_id = NEW.issue_id))), '', TRUE, 'blockers_done', NATIVE_NOW() WHERE (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT NEW.workspace_id AS ws, NEW.issue_id AS target) AS __native_function_args) ON CONFLICT(issue_id, system_rule) WHERE NOT system_rule IS NULL DO UPDATE SET condition = excluded.condition, condition_state = '', next_fire_at = NATIVE_NOW();
END;

CREATE TRIGGER "_native_issue_blocker_change_update" AFTER UPDATE ON "issue_blocker" BEGIN
SELECT RAISE(ABORT, 'native-pg:23514:issue_blocker_cycle:Blockers cannot form a cycle (including stages)') WHERE EXISTS(WITH RECURSIVE chain(id) AS (SELECT blocker_issue_id FROM effective_issue_blocker WHERE workspace_id = NEW.workspace_id AND issue_id = NEW.issue_id UNION SELECT b.blocker_issue_id FROM effective_issue_blocker AS b JOIN chain AS c ON b.issue_id = c.id WHERE b.workspace_id = NEW.workspace_id) SELECT 1 FROM chain WHERE id = NEW.issue_id);
SELECT RAISE(ABORT, 'native-pg:23514:issue_blocker_ancestor:Parent and child issues cannot block each other') WHERE EXISTS(WITH RECURSIVE ancestors(id) AS (SELECT NEW.issue_id UNION SELECT i.parent_issue_id FROM issue AS i JOIN ancestors AS a ON i.id = a.id WHERE i.workspace_id = NEW.workspace_id AND NOT i.parent_issue_id IS NULL), descendants(id) AS (SELECT NEW.issue_id UNION SELECT i.id FROM issue AS i JOIN descendants AS d ON i.parent_issue_id = d.id WHERE i.workspace_id = NEW.workspace_id) SELECT 1 FROM issue_blocker AS b JOIN ancestors AS a ON a.id = b.issue_id JOIN descendants AS d ON d.id = b.blocker_issue_id WHERE b.workspace_id = NEW.workspace_id UNION ALL SELECT 1 FROM issue_blocker AS b JOIN ancestors AS a ON a.id = b.blocker_issue_id JOIN descendants AS d ON d.id = b.issue_id WHERE b.workspace_id = NEW.workspace_id);
UPDATE issue_wakeup SET next_fire_at = NATIVE_NOW() WHERE workspace_id = NEW.workspace_id AND issue_id = NEW.issue_id AND system_rule = 'blockers_done' AND NOT (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT NEW.workspace_id AS ws, NEW.issue_id AS target) AS __native_function_args);
INSERT INTO issue_wakeup (id, workspace_id, issue_id, instruction, kind, mode, event_types, timezone, condition, condition_state, enabled, system_rule, next_fire_at) SELECT gen_random_uuid(), NEW.workspace_id, NEW.issue_id, '', 'event', 'continuous', JSON_ARRAY('issue.status_changed'), 'UTC', JSON_OBJECT('type', 'blockers_done', 'blockers', JSON((SELECT JSON_GROUP_ARRAY(JSON(JSON_OBJECT('id', i.id, 'identifier', w.issue_prefix || '-' || i.number, 'title', i.title, 'status', i.status, 'via', b.via, 'project_id', i.project_id, 'private', JSON(CASE WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') IS NULL THEN NULL WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') THEN 'true' ELSE 'false' END)))) FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = NEW.workspace_id JOIN workspace AS w ON w.id = NEW.workspace_id WHERE b.workspace_id = NEW.workspace_id AND b.issue_id = NEW.issue_id))), '', TRUE, 'blockers_done', NATIVE_NOW() WHERE (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT NEW.workspace_id AS ws, NEW.issue_id AS target) AS __native_function_args) ON CONFLICT(issue_id, system_rule) WHERE NOT system_rule IS NULL DO UPDATE SET condition = excluded.condition, condition_state = '', next_fire_at = NATIVE_NOW();
END;

CREATE TRIGGER "_native_issue_blocker_change_delete" AFTER DELETE ON "issue_blocker" BEGIN
UPDATE issue_wakeup SET next_fire_at = NATIVE_NOW() WHERE workspace_id = OLD.workspace_id AND issue_id = OLD.issue_id AND system_rule = 'blockers_done' AND NOT (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT OLD.workspace_id AS ws, OLD.issue_id AS target) AS __native_function_args);
INSERT INTO issue_wakeup (id, workspace_id, issue_id, instruction, kind, mode, event_types, timezone, condition, condition_state, enabled, system_rule, next_fire_at) SELECT gen_random_uuid(), OLD.workspace_id, OLD.issue_id, '', 'event', 'continuous', JSON_ARRAY('issue.status_changed'), 'UTC', JSON_OBJECT('type', 'blockers_done', 'blockers', JSON((SELECT JSON_GROUP_ARRAY(JSON(JSON_OBJECT('id', i.id, 'identifier', w.issue_prefix || '-' || i.number, 'title', i.title, 'status', i.status, 'via', b.via, 'project_id', i.project_id, 'private', JSON(CASE WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') IS NULL THEN NULL WHEN EXISTS(SELECT 1 FROM project AS p WHERE p.id = i.project_id AND p.visibility = 'private') THEN 'true' ELSE 'false' END)))) FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = OLD.workspace_id JOIN workspace AS w ON w.id = OLD.workspace_id WHERE b.workspace_id = OLD.workspace_id AND b.issue_id = OLD.issue_id))), '', TRUE, 'blockers_done', NATIVE_NOW() WHERE (SELECT (SELECT EXISTS(SELECT 1 FROM effective_issue_blocker AS b JOIN issue AS i ON i.id = b.blocker_issue_id AND i.workspace_id = b.workspace_id WHERE b.workspace_id = ws AND b.issue_id = target AND NOT i.status IN ('done', 'cancelled') AND NOT EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = ws AND s.key = i.status AND s.category IN ('done', 'closed')))) FROM (SELECT OLD.workspace_id AS ws, OLD.issue_id AS target) AS __native_function_args) ON CONFLICT(issue_id, system_rule) WHERE NOT system_rule IS NULL DO UPDATE SET condition = excluded.condition, condition_state = '', next_fire_at = NATIVE_NOW();
END;

CREATE TRIGGER "_native_capture_task_wakeup_insert" AFTER INSERT ON "agent_task_queue" WHEN NOT NEW.issue_id IS NULL AND NEW.status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory', 'completed', 'failed', 'cancelled') BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.issue_id AS issue_id, CASE NEW.status WHEN 'running' THEN 'task.started' ELSE 'task.' || NEW.status END AS event_type, CASE WHEN NEW.status IN ('completed', 'failed', 'cancelled') THEN NEW.id || ':' || NEW.status ELSE gen_random_uuid() END AS event_key, COALESCE((NEW.agent_id), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NEW.id AS task_id, JSON_OBJECT('task_id', NEW.id, 'agent_id', NEW.agent_id, 'status', NEW.status, 'previous_status', NULL, 'retry_of_task_id', NEW.retry_of_task_id, 'rerun_of_task_id', NEW.rerun_of_task_id) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_task_wakeup_update" AFTER UPDATE OF status ON "agent_task_queue" WHEN NOT NEW.issue_id IS NULL AND NEW.status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory', 'completed', 'failed', 'cancelled') AND OLD.status IS DISTINCT FROM NEW.status BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.issue_id AS issue_id, CASE NEW.status WHEN 'running' THEN 'task.started' ELSE 'task.' || NEW.status END AS event_type, CASE WHEN NEW.status IN ('completed', 'failed', 'cancelled') THEN NEW.id || ':' || NEW.status ELSE gen_random_uuid() END AS event_key, COALESCE((NEW.agent_id), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NEW.id AS task_id, JSON_OBJECT('task_id', NEW.id, 'agent_id', NEW.agent_id, 'status', NEW.status, 'previous_status', OLD.status, 'retry_of_task_id', NEW.retry_of_task_id, 'rerun_of_task_id', NEW.rerun_of_task_id) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_comment_wakeup_insert" AFTER INSERT ON "comment" WHEN TRUE BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.issue_id AS issue_id, 'comment.created' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = COALESCE(NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')), NEW.source_task_id)), CASE WHEN NEW.author_type = 'agent' THEN NEW.author_id END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, COALESCE(NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')), NEW.source_task_id) AS task_id, NATIVE_JSON_CONCAT(JSON_OBJECT('comment_id', NEW.id, 'parent_comment_id', NEW.parent_id, 'thread_id', COALESCE((SELECT (WITH RECURSIVE ancestors AS (SELECT c.id, c.parent_id, c.issue_id, ',' || c.id || ',' AS path FROM comment AS c WHERE c.id = comment_id UNION ALL SELECT p.id, p.parent_id, p.issue_id, a.path || p.id || ',' FROM ancestors AS a JOIN comment AS p ON p.id = a.parent_id AND p.issue_id = a.issue_id WHERE INSTR(a.path, ',' || p.id || ',') = 0) SELECT COALESCE((SELECT id FROM ancestors ORDER BY LENGTH(path) DESC NULLS FIRST LIMIT 1), comment_id)) FROM (SELECT NEW.parent_id AS comment_id) AS __native_function_args), NEW.id), 'author_type', NEW.author_type, 'author_id', NEW.author_id), JSON_OBJECT('actor_type', NEW.author_type, 'actor_id', NEW.author_id)) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_comment_wakeup_update" AFTER UPDATE ON "comment" WHEN (OLD.deleted_at IS NULL AND NOT NEW.deleted_at IS NULL) OR (NEW.deleted_at IS NULL AND (OLD.resolved_at IS DISTINCT FROM NEW.resolved_at OR OLD.content IS DISTINCT FROM NEW.content)) BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.issue_id AS issue_id, CASE WHEN OLD.deleted_at IS NULL AND NOT NEW.deleted_at IS NULL THEN 'comment.deleted' WHEN OLD.resolved_at IS NULL AND NOT NEW.resolved_at IS NULL THEN 'comment.resolved' WHEN NOT OLD.resolved_at IS NULL AND NEW.resolved_at IS NULL THEN 'comment.unresolved' ELSE 'comment.updated' END AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('comment_id', NEW.id, 'parent_comment_id', NEW.parent_id, 'thread_id', COALESCE((SELECT (WITH RECURSIVE ancestors AS (SELECT c.id, c.parent_id, c.issue_id, ',' || c.id || ',' AS path FROM comment AS c WHERE c.id = comment_id UNION ALL SELECT p.id, p.parent_id, p.issue_id, a.path || p.id || ',' FROM ancestors AS a JOIN comment AS p ON p.id = a.parent_id AND p.issue_id = a.issue_id WHERE INSTR(a.path, ',' || p.id || ',') = 0) SELECT COALESCE((SELECT id FROM ancestors ORDER BY LENGTH(path) DESC NULLS FIRST LIMIT 1), comment_id)) FROM (SELECT NEW.parent_id AS comment_id) AS __native_function_args), NEW.id), 'author_type', NEW.author_type, 'author_id', NEW.author_id) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_comment_wakeup_delete" AFTER DELETE ON "comment" WHEN OLD.deleted_at IS NULL BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT OLD.issue_id AS issue_id, 'comment.deleted' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('comment_id', OLD.id, 'parent_comment_id', OLD.parent_id, 'thread_id', COALESCE((SELECT (WITH RECURSIVE ancestors AS (SELECT c.id, c.parent_id, c.issue_id, ',' || c.id || ',' AS path FROM comment AS c WHERE c.id = comment_id UNION ALL SELECT p.id, p.parent_id, p.issue_id, a.path || p.id || ',' FROM ancestors AS a JOIN comment AS p ON p.id = a.parent_id AND p.issue_id = a.issue_id WHERE INSTR(a.path, ',' || p.id || ',') = 0) SELECT COALESCE((SELECT id FROM ancestors ORDER BY LENGTH(path) DESC NULLS FIRST LIMIT 1), comment_id)) FROM (SELECT OLD.parent_id AS comment_id) AS __native_function_args), OLD.id), 'author_type', OLD.author_type, 'author_id', OLD.author_id) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_issue_label_wakeup_insert" AFTER INSERT ON "issue_to_label" BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.issue_id AS issue_id, 'issue.labels_changed' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('label_id', NEW.label_id, 'action', 'added') AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_comment_reaction_wakeup_insert" AFTER INSERT ON "comment_reaction" BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT (SELECT issue_id FROM comment WHERE id = NEW.comment_id AND workspace_id = NEW.workspace_id) AS issue_id, 'reaction.added' AS event_type, gen_random_uuid() AS event_key, COALESCE((CASE WHEN NOT NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) IS NULL THEN (SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))) WHEN NEW.actor_type = 'agent' THEN NEW.actor_id END), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, NATIVE_JSON_CONCAT(JSON_OBJECT('reaction_id', NEW.id, 'target_type', 'comment', 'target_id', NEW.comment_id, 'emoji', NEW.emoji, 'reaction_actor_type', NEW.actor_type, 'reaction_actor_id', NEW.actor_id), JSON_OBJECT('actor_type', NEW.actor_type, 'actor_id', NEW.actor_id)) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_issue_reaction_wakeup_insert" AFTER INSERT ON "issue_reaction" BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.issue_id AS issue_id, 'reaction.added' AS event_type, gen_random_uuid() AS event_key, COALESCE((CASE WHEN NOT NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) IS NULL THEN (SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))) WHEN NEW.actor_type = 'agent' THEN NEW.actor_id END), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, NATIVE_JSON_CONCAT(JSON_OBJECT('reaction_id', NEW.id, 'target_type', 'issue', 'target_id', NEW.issue_id, 'emoji', NEW.emoji, 'reaction_actor_type', NEW.actor_type, 'reaction_actor_id', NEW.actor_id), JSON_OBJECT('actor_type', NEW.actor_type, 'actor_id', NEW.actor_id)) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_issue_label_wakeup_delete" AFTER DELETE ON "issue_to_label" BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT OLD.issue_id AS issue_id, 'issue.labels_changed' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('label_id', OLD.label_id, 'action', 'removed') AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_comment_reaction_wakeup_delete" AFTER DELETE ON "comment_reaction" BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT (SELECT issue_id FROM comment WHERE id = OLD.comment_id AND workspace_id = OLD.workspace_id) AS issue_id, 'reaction.removed' AS event_type, gen_random_uuid() AS event_key, COALESCE(((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('reaction_id', OLD.id, 'target_type', 'comment', 'target_id', OLD.comment_id, 'emoji', OLD.emoji, 'reaction_actor_type', OLD.actor_type, 'reaction_actor_id', OLD.actor_id) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_issue_reaction_wakeup_delete" AFTER DELETE ON "issue_reaction" BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT OLD.issue_id AS issue_id, 'reaction.removed' AS event_type, gen_random_uuid() AS event_key, COALESCE(((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('reaction_id', OLD.id, 'target_type', 'issue', 'target_id', OLD.issue_id, 'emoji', OLD.emoji, 'reaction_actor_type', OLD.actor_type, 'reaction_actor_id', OLD.actor_id) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_issue_collaboration_wakeup_update" AFTER UPDATE ON "issue" WHEN (OLD.title IS DISTINCT FROM NEW.title OR OLD.description IS DISTINCT FROM NEW.description OR OLD.status IS DISTINCT FROM NEW.status OR OLD.priority IS DISTINCT FROM NEW.priority OR OLD.assignee_type IS DISTINCT FROM NEW.assignee_type OR OLD.assignee_id IS DISTINCT FROM NEW.assignee_id OR OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id OR OLD.project_id IS DISTINCT FROM NEW.project_id OR OLD.due_date IS DISTINCT FROM NEW.due_date OR OLD.start_date IS DISTINCT FROM NEW.start_date OR OLD.stage IS DISTINCT FROM NEW.stage OR OLD.properties IS DISTINCT FROM NEW.properties OR OLD.metadata IS DISTINCT FROM NEW.metadata OR OLD.acceptance_criteria IS DISTINCT FROM NEW.acceptance_criteria OR OLD.context_refs IS DISTINCT FROM NEW.context_refs OR OLD.triage_state IS DISTINCT FROM NEW.triage_state) AND EXISTS(SELECT 1 FROM issue_wakeup WHERE issue_id = NEW.id AND enabled AND kind = 'event') BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.id AS issue_id, 'issue.updated' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('changed_fields', JSON((SELECT JSON_GROUP_ARRAY(k ORDER BY k NULLS LAST) FROM (SELECT column1 AS k, column2 AS changed FROM (VALUES ('title', OLD.title IS DISTINCT FROM NEW.title), ('description', OLD.description IS DISTINCT FROM NEW.description), ('status', OLD.status IS DISTINCT FROM NEW.status), ('priority', OLD.priority IS DISTINCT FROM NEW.priority), ('assignee_type', OLD.assignee_type IS DISTINCT FROM NEW.assignee_type), ('assignee_id', OLD.assignee_id IS DISTINCT FROM NEW.assignee_id), ('parent_issue_id', OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id), ('project_id', OLD.project_id IS DISTINCT FROM NEW.project_id), ('due_date', OLD.due_date IS DISTINCT FROM NEW.due_date), ('start_date', OLD.start_date IS DISTINCT FROM NEW.start_date), ('stage', OLD.stage IS DISTINCT FROM NEW.stage), ('properties', OLD.properties IS DISTINCT FROM NEW.properties), ('metadata', OLD.metadata IS DISTINCT FROM NEW.metadata), ('acceptance_criteria', OLD.acceptance_criteria IS DISTINCT FROM NEW.acceptance_criteria), ('context_refs', OLD.context_refs IS DISTINCT FROM NEW.context_refs), ('triage_state', OLD.triage_state IS DISTINCT FROM NEW.triage_state))) AS changes WHERE changed))) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.id AS issue_id, 'issue.status_changed' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('previous_status', OLD.status, 'status', NEW.status, 'previous_category', (SELECT category FROM issue_status WHERE workspace_id = OLD.workspace_id AND key = OLD.status), 'category', (SELECT category FROM issue_status WHERE workspace_id = NEW.workspace_id AND key = NEW.status)) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE (OLD.status IS DISTINCT FROM NEW.status) AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.id AS issue_id, 'issue.assignee_changed' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('previous_assignee_id', OLD.assignee_id, 'assignee_id', NEW.assignee_id, 'previous_assignee_type', OLD.assignee_type, 'assignee_type', NEW.assignee_type) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE (OLD.assignee_id IS DISTINCT FROM NEW.assignee_id OR OLD.assignee_type IS DISTINCT FROM NEW.assignee_type) AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.id AS issue_id, 'issue.parent_changed' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('previous_parent_issue_id', OLD.parent_issue_id, 'parent_issue_id', NEW.parent_issue_id) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE (OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id) AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.id AS issue_id, 'issue.project_changed' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('previous_project_id', OLD.project_id, 'project_id', NEW.project_id) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE (OLD.project_id IS DISTINCT FROM NEW.project_id) AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.id AS issue_id, 'issue.properties_changed' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('changed_fields', JSON((SELECT JSON_GROUP_ARRAY(k ORDER BY k NULLS LAST) FROM (SELECT key AS k FROM JSON_EACH(OLD.properties) AS jsonb_each UNION SELECT key AS k FROM JSON_EACH(NEW.properties) AS jsonb_each) AS keys WHERE OLD.properties -> k IS DISTINCT FROM NEW.properties -> k))) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE (OLD.properties IS DISTINCT FROM NEW.properties) AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT NEW.id AS issue_id, 'issue.metadata_changed' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('changed_fields', JSON((SELECT JSON_GROUP_ARRAY(k ORDER BY k NULLS LAST) FROM (SELECT key AS k FROM JSON_EACH(OLD.metadata) AS jsonb_each UNION SELECT key AS k FROM JSON_EACH(NEW.metadata) AS jsonb_each) AS keys WHERE OLD.metadata -> k IS DISTINCT FROM NEW.metadata -> k))) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE (OLD.metadata IS DISTINCT FROM NEW.metadata) AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_attachment_wakeup_insert" AFTER INSERT ON "attachment" BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT CASE WHEN NOT NEW.comment_id IS NULL THEN (SELECT issue_id FROM comment WHERE id = NEW.comment_id AND workspace_id = NEW.workspace_id) ELSE NEW.issue_id END AS issue_id, 'attachment.attached' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('attachment_id', NEW.id, 'target_type', CASE WHEN NOT NEW.comment_id IS NULL THEN 'comment' ELSE 'issue' END, 'target_id', COALESCE(NEW.comment_id, NEW.issue_id)) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE NEW.source_context_id IS NULL AND NEW.chat_session_id IS NULL AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_attachment_wakeup_delete" AFTER DELETE ON "attachment" BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT CASE WHEN NOT OLD.comment_id IS NULL THEN (SELECT issue_id FROM comment WHERE id = OLD.comment_id AND workspace_id = OLD.workspace_id) ELSE OLD.issue_id END AS issue_id, 'attachment.detached' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('attachment_id', OLD.id, 'target_type', CASE WHEN NOT OLD.comment_id IS NULL THEN 'comment' ELSE 'issue' END, 'target_id', COALESCE(OLD.comment_id, OLD.issue_id)) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE OLD.source_context_id IS NULL AND OLD.chat_session_id IS NULL AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_capture_attachment_wakeup_update" AFTER UPDATE OF issue_id,comment_id ON "attachment" WHEN COALESCE(OLD.comment_id, OLD.issue_id) IS DISTINCT FROM COALESCE(NEW.comment_id, NEW.issue_id) BEGIN
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT CASE WHEN NOT OLD.comment_id IS NULL THEN (SELECT issue_id FROM comment WHERE id = OLD.comment_id AND workspace_id = OLD.workspace_id) ELSE OLD.issue_id END AS issue_id, 'attachment.detached' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('attachment_id', OLD.id, 'target_type', CASE WHEN NOT OLD.comment_id IS NULL THEN 'comment' ELSE 'issue' END, 'target_id', COALESCE(OLD.comment_id, OLD.issue_id)) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE OLD.source_context_id IS NULL AND OLD.chat_session_id IS NULL AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
INSERT INTO issue_wakeup_receipt (id, wakeup_id, revision, event_key, event_type, payload, coalesce_key) SELECT gen_random_uuid(), w.id, w.revision, e.event_key, e.event_type, NATIVE_JSON_CONCAT(e.evidence, JSON_OBJECT('coalesced_count', 1, 'first_occurred_at', JSON(e.evidence -> '$.occurred_at'))), e.event_type FROM (SELECT r.*, NATIVE_JSON_CONCAT(JSON_OBJECT('event_id', r.event_key, 'event_type', r.event_type, 'version', 1, 'occurred_at', NATIVE_NOW(), 'workspace_id', i.workspace_id, 'issue_id', r.issue_id, 'source_task_id', r.task_id, 'agent_id', r.agent_id, 'actor_type', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_type'), ''), CASE WHEN NOT r.agent_id IS NULL THEN 'agent' ELSE 'system' END), 'actor_id', COALESCE(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), ''), r.agent_id)), r.source_payload) AS evidence FROM (SELECT CASE WHEN NOT NEW.comment_id IS NULL THEN (SELECT issue_id FROM comment WHERE id = NEW.comment_id AND workspace_id = NEW.workspace_id) ELSE NEW.issue_id END AS issue_id, 'attachment.attached' AS event_type, gen_random_uuid() AS event_key, COALESCE((COALESCE((SELECT agent_id FROM agent_task_queue WHERE id = NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), ''))), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END)), CASE WHEN (SELECT value FROM _native_setting WHERE name = 'multica.actor_type') = 'agent' THEN NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.actor_id'), '')) END) AS agent_id, NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.source_task_id'), '')) AS task_id, JSON_OBJECT('attachment_id', NEW.id, 'target_type', CASE WHEN NOT NEW.comment_id IS NULL THEN 'comment' ELSE 'issue' END, 'target_id', COALESCE(NEW.comment_id, NEW.issue_id)) AS source_payload LIMIT 1) AS r JOIN issue AS i ON i.id = r.issue_id WHERE NOT (i.status IN ('done', 'cancelled') OR EXISTS(SELECT 1 FROM issue_status AS s WHERE s.workspace_id = i.workspace_id AND s.key = i.status AND s.category IN ('done', 'closed'))) LIMIT 1) AS e JOIN issue_wakeup AS w ON w.issue_id = e.issue_id AND w.enabled AND w.kind = 'event' JOIN issue AS owner ON owner.id = e.issue_id AND owner.workspace_id = w.workspace_id WHERE NEW.source_context_id IS NULL AND NEW.chat_session_id IS NULL AND e.event_type IN (SELECT value FROM JSON_EACH(w.event_types)) AND (w.filter_actor_type IS NULL OR (w.filter_actor_type = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_type'), 1) AND w.filter_actor_id = NATIVE_JSON_TEXT(e.evidence, JSON_ARRAY('actor_id'), 1))) AND (w.filter_agent_id IS NULL OR w.filter_agent_id = e.agent_id) AND (w.filter_task_id IS NULL OR w.filter_task_id = e.task_id) AND (e.task_id IS NULL OR w.source_task_id IS DISTINCT FROM e.task_id) AND NOT EXISTS(SELECT 1 FROM agent_task_queue AS t WHERE t.id = e.task_id AND NATIVE_JSON_TEXT(t.context, JSON_ARRAY('wakeup_id'), 1) = w.id) AND (NOT e.event_type LIKE 'issue.%' OR w.agent_id IS NULL OR w.agent_id IS DISTINCT FROM NATIVE_UUID(NULLIF((SELECT value FROM _native_setting WHERE name = 'multica.handed_to_agent'), ''))) AND NOT EXISTS(SELECT 1 FROM issue_wakeup_receipt AS retained WHERE retained.wakeup_id = w.id AND retained.revision = w.revision AND retained.event_key = e.event_key) ON CONFLICT(wakeup_id, revision, coalesce_key) WHERE processed_at IS NULL AND NOT coalesce_key IS NULL DO UPDATE SET id = excluded.id, payload = NATIVE_JSON_CONCAT(excluded.payload, JSON_OBJECT('coalesced_count', COALESCE(CAST((NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('coalesced_count'), 1)) AS INTEGER), 1) + 1, 'first_occurred_at', JSON(issue_wakeup_receipt.payload -> '$.first_occurred_at'))) WHERE issue_wakeup_receipt.event_key <> excluded.event_key AND NATIVE_JSON_TEXT(issue_wakeup_receipt.payload, JSON_ARRAY('event_id'), 1) IS DISTINCT FROM excluded.event_key;
END;

CREATE TRIGGER "_native_trg_atq_dirty_hourly_update" BEFORE UPDATE OF runtime_id,issue_id,squad_id,usage_squad_id ON "agent_task_queue" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' AND (OLD.runtime_id IS DISTINCT FROM NEW.runtime_id OR OLD.issue_id IS DISTINCT FROM NEW.issue_id OR COALESCE(OLD.usage_squad_id, OLD.squad_id) IS DISTINCT FROM COALESCE(NEW.usage_squad_id, NEW.squad_id)) BEGIN
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model, enqueued_at) SELECT DISTINCT (SELECT (SELECT NATIVE_AT_TIMEZONE((NATIVE_DATE_TRUNC('hour', NATIVE_AT_TIMEZONE(ts, 'UTC', 0))), 'UTC', 0)) FROM (SELECT tu.created_at AS ts) AS __native_function_args), a.workspace_id, OLD.runtime_id, OLD.agent_id, i_old.project_id, COALESCE(OLD.usage_squad_id, OLD.squad_id), tu.provider, tu.model, (SELECT value FROM _native_setting WHERE name = '__transaction_now') FROM task_usage AS tu JOIN agent AS a ON a.id = OLD.agent_id LEFT JOIN issue AS i_old ON i_old.id = OLD.issue_id WHERE tu.task_id = OLD.id AND (NOT OLD.runtime_id IS NULL) ON CONFLICT(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model) DO UPDATE SET enqueued_at = GREATEST(task_usage_hourly_dirty.enqueued_at, EXCLUDED.enqueued_at);
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model, enqueued_at) SELECT DISTINCT (SELECT (SELECT NATIVE_AT_TIMEZONE((NATIVE_DATE_TRUNC('hour', NATIVE_AT_TIMEZONE(ts, 'UTC', 0))), 'UTC', 0)) FROM (SELECT tu.created_at AS ts) AS __native_function_args), a.workspace_id, NEW.runtime_id, NEW.agent_id, i_new.project_id, COALESCE(NEW.usage_squad_id, NEW.squad_id), tu.provider, tu.model, (SELECT value FROM _native_setting WHERE name = '__transaction_now') FROM task_usage AS tu JOIN agent AS a ON a.id = NEW.agent_id LEFT JOIN issue AS i_new ON i_new.id = NEW.issue_id WHERE tu.task_id = NEW.id AND (NOT NEW.runtime_id IS NULL) ON CONFLICT(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model) DO UPDATE SET enqueued_at = GREATEST(task_usage_hourly_dirty.enqueued_at, EXCLUDED.enqueued_at);
END;

CREATE TRIGGER "_native_trg_atq_dirty_hourly_delete" BEFORE DELETE ON "agent_task_queue" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model, enqueued_at) SELECT DISTINCT (SELECT (SELECT NATIVE_AT_TIMEZONE((NATIVE_DATE_TRUNC('hour', NATIVE_AT_TIMEZONE(ts, 'UTC', 0))), 'UTC', 0)) FROM (SELECT tu.created_at AS ts) AS __native_function_args), a.workspace_id, OLD.runtime_id, OLD.agent_id, i.project_id, COALESCE(OLD.usage_squad_id, OLD.squad_id), tu.provider, tu.model, (SELECT value FROM _native_setting WHERE name = '__transaction_now') FROM task_usage AS tu JOIN agent AS a ON a.id = OLD.agent_id LEFT JOIN issue AS i ON i.id = OLD.issue_id WHERE tu.task_id = OLD.id AND (NOT OLD.runtime_id IS NULL) ON CONFLICT(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model) DO UPDATE SET enqueued_at = GREATEST(task_usage_hourly_dirty.enqueued_at, EXCLUDED.enqueued_at);
END;

CREATE TRIGGER "_native_trg_issue_delete_dirty_hourly_delete" BEFORE DELETE ON "issue" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model, enqueued_at) SELECT DISTINCT (SELECT (SELECT NATIVE_AT_TIMEZONE((NATIVE_DATE_TRUNC('hour', NATIVE_AT_TIMEZONE(ts, 'UTC', 0))), 'UTC', 0)) FROM (SELECT tu.created_at AS ts) AS __native_function_args), OLD.workspace_id, atq.runtime_id, atq.agent_id, OLD.project_id, COALESCE(atq.usage_squad_id, atq.squad_id), tu.provider, tu.model, (SELECT value FROM _native_setting WHERE name = '__transaction_now') FROM agent_task_queue AS atq JOIN task_usage AS tu ON tu.task_id = atq.id WHERE atq.issue_id = OLD.id AND NOT atq.runtime_id IS NULL ON CONFLICT(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model) DO UPDATE SET enqueued_at = GREATEST(task_usage_hourly_dirty.enqueued_at, EXCLUDED.enqueued_at);
END;

CREATE TRIGGER "_native_trg_issue_project_dirty_hourly_update" BEFORE UPDATE OF project_id ON "issue" WHEN OLD.project_id IS DISTINCT FROM NEW.project_id BEGIN
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model, enqueued_at) SELECT DISTINCT (SELECT (SELECT NATIVE_AT_TIMEZONE((NATIVE_DATE_TRUNC('hour', NATIVE_AT_TIMEZONE(ts, 'UTC', 0))), 'UTC', 0)) FROM (SELECT tu.created_at AS ts) AS __native_function_args), NEW.workspace_id, atq.runtime_id, atq.agent_id, OLD.project_id, COALESCE(atq.usage_squad_id, atq.squad_id), tu.provider, tu.model, (SELECT value FROM _native_setting WHERE name = '__transaction_now') FROM agent_task_queue AS atq JOIN task_usage AS tu ON tu.task_id = atq.id WHERE atq.issue_id = NEW.id AND NOT atq.runtime_id IS NULL ON CONFLICT(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model) DO UPDATE SET enqueued_at = GREATEST(task_usage_hourly_dirty.enqueued_at, EXCLUDED.enqueued_at);
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model, enqueued_at) SELECT DISTINCT (SELECT (SELECT NATIVE_AT_TIMEZONE((NATIVE_DATE_TRUNC('hour', NATIVE_AT_TIMEZONE(ts, 'UTC', 0))), 'UTC', 0)) FROM (SELECT tu.created_at AS ts) AS __native_function_args), NEW.workspace_id, atq.runtime_id, atq.agent_id, NEW.project_id, COALESCE(atq.usage_squad_id, atq.squad_id), tu.provider, tu.model, (SELECT value FROM _native_setting WHERE name = '__transaction_now') FROM agent_task_queue AS atq JOIN task_usage AS tu ON tu.task_id = atq.id WHERE atq.issue_id = NEW.id AND NOT atq.runtime_id IS NULL ON CONFLICT(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model) DO UPDATE SET enqueued_at = GREATEST(task_usage_hourly_dirty.enqueued_at, EXCLUDED.enqueued_at);
END;

CREATE TRIGGER "_native_trg_tu_dirty_hourly_delete" BEFORE DELETE ON "task_usage" WHEN (SELECT value FROM _native_setting WHERE name = 'multica.workspace_teardown') IS DISTINCT FROM 'on' BEGIN
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model, enqueued_at) SELECT (SELECT (SELECT NATIVE_AT_TIMEZONE((NATIVE_DATE_TRUNC('hour', NATIVE_AT_TIMEZONE(ts, 'UTC', 0))), 'UTC', 0)) FROM (SELECT OLD.created_at AS ts) AS __native_function_args), a.workspace_id, atq.runtime_id, atq.agent_id, i.project_id, COALESCE(atq.usage_squad_id, atq.squad_id), OLD.provider, OLD.model, (SELECT value FROM _native_setting WHERE name = '__transaction_now') FROM agent_task_queue AS atq JOIN agent AS a ON a.id = atq.agent_id LEFT JOIN issue AS i ON i.id = atq.issue_id WHERE atq.id = OLD.task_id AND NOT atq.runtime_id IS NULL ON CONFLICT(bucket_hour, workspace_id, runtime_id, agent_id, COALESCE(project_id, CHAR(0)), COALESCE(squad_id, CHAR(0)), provider, model) DO UPDATE SET enqueued_at = GREATEST(task_usage_hourly_dirty.enqueued_at, EXCLUDED.enqueued_at);
END;

CREATE TRIGGER "_native_mirror_dingtalk_group_presence_bot_identity_insert" AFTER INSERT ON "dingtalk_group_presence" WHEN NOT (NEW.bot_name = '' AND NEW.bot_identity_issue = '') AND NOT EXISTS(SELECT 1 FROM dingtalk_bot_identity AS identity WHERE identity.installation_id = NEW.installation_id AND identity.workspace_id = NEW.workspace_id AND identity.bot_name = NEW.bot_name AND identity.bot_identity_issue = NEW.bot_identity_issue) BEGIN
INSERT INTO dingtalk_bot_identity (workspace_id, installation_id, bot_name, bot_identity_issue, created_at, updated_at) VALUES (NEW.workspace_id, NEW.installation_id, NEW.bot_name, NEW.bot_identity_issue, (SELECT value FROM _native_setting WHERE name = '__transaction_now'), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(installation_id) DO UPDATE SET workspace_id = EXCLUDED.workspace_id, bot_name = CASE WHEN EXCLUDED.bot_name <> '' THEN EXCLUDED.bot_name ELSE dingtalk_bot_identity.bot_name END, bot_identity_issue = CASE WHEN EXCLUDED.bot_identity_issue <> '' THEN EXCLUDED.bot_identity_issue WHEN EXCLUDED.bot_name <> '' THEN '' ELSE dingtalk_bot_identity.bot_identity_issue END, updated_at = (SELECT value FROM _native_setting WHERE name = '__transaction_now');
END;

CREATE TRIGGER "_native_mirror_dingtalk_group_presence_bot_identity_update" AFTER UPDATE OF bot_name,bot_identity_issue ON "dingtalk_group_presence" WHEN NOT (NEW.bot_name = '' AND NEW.bot_identity_issue = '') AND NOT EXISTS(SELECT 1 FROM dingtalk_bot_identity AS identity WHERE identity.installation_id = NEW.installation_id AND identity.workspace_id = NEW.workspace_id AND identity.bot_name = NEW.bot_name AND identity.bot_identity_issue = NEW.bot_identity_issue) BEGIN
INSERT INTO dingtalk_bot_identity (workspace_id, installation_id, bot_name, bot_identity_issue, created_at, updated_at) VALUES (NEW.workspace_id, NEW.installation_id, NEW.bot_name, NEW.bot_identity_issue, (SELECT value FROM _native_setting WHERE name = '__transaction_now'), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(installation_id) DO UPDATE SET workspace_id = EXCLUDED.workspace_id, bot_name = CASE WHEN EXCLUDED.bot_name <> '' THEN EXCLUDED.bot_name ELSE dingtalk_bot_identity.bot_name END, bot_identity_issue = CASE WHEN EXCLUDED.bot_identity_issue <> '' THEN EXCLUDED.bot_identity_issue WHEN EXCLUDED.bot_name <> '' THEN '' ELSE dingtalk_bot_identity.bot_identity_issue END, updated_at = (SELECT value FROM _native_setting WHERE name = '__transaction_now');
END;

CREATE TRIGGER "_native_mirror_legacy_dingtalk_group_route_presence_insert" AFTER INSERT ON "dingtalk_group_route" BEGIN
INSERT INTO dingtalk_group_presence (workspace_id, installation_id, conversation_id, conversation_title, first_seen_at, last_active_at, mention_count, created_at, updated_at) VALUES (NEW.workspace_id, NEW.installation_id, NEW.conversation_id, NEW.conversation_title, NEW.discovered_at, CASE WHEN TRUE THEN (SELECT value FROM _native_setting WHERE name = '__transaction_now') ELSE NULL END, CASE WHEN TRUE THEN 1 ELSE 0 END, (SELECT value FROM _native_setting WHERE name = '__transaction_now'), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(installation_id, conversation_id) DO UPDATE SET workspace_id = EXCLUDED.workspace_id, conversation_title = CASE WHEN EXCLUDED.conversation_title <> '' THEN EXCLUDED.conversation_title ELSE dingtalk_group_presence.conversation_title END, first_seen_at = dingtalk_group_presence.first_seen_at, last_active_at = CASE WHEN TRUE THEN (SELECT value FROM _native_setting WHERE name = '__transaction_now') ELSE dingtalk_group_presence.last_active_at END, mention_count = dingtalk_group_presence.mention_count + CASE WHEN TRUE THEN 1 ELSE 0 END, updated_at = (SELECT value FROM _native_setting WHERE name = '__transaction_now');
END;

CREATE TRIGGER "_native_mirror_legacy_dingtalk_group_route_presence_update" AFTER UPDATE ON "dingtalk_group_route" BEGIN
INSERT INTO dingtalk_group_presence (workspace_id, installation_id, conversation_id, conversation_title, first_seen_at, last_active_at, mention_count, created_at, updated_at) VALUES (NEW.workspace_id, NEW.installation_id, NEW.conversation_id, NEW.conversation_title, NEW.discovered_at, CASE WHEN (NEW.revision = OLD.revision) THEN (SELECT value FROM _native_setting WHERE name = '__transaction_now') ELSE NULL END, CASE WHEN (NEW.revision = OLD.revision) THEN 1 ELSE 0 END, (SELECT value FROM _native_setting WHERE name = '__transaction_now'), (SELECT value FROM _native_setting WHERE name = '__transaction_now')) ON CONFLICT(installation_id, conversation_id) DO UPDATE SET workspace_id = EXCLUDED.workspace_id, conversation_title = CASE WHEN EXCLUDED.conversation_title <> '' THEN EXCLUDED.conversation_title ELSE dingtalk_group_presence.conversation_title END, first_seen_at = dingtalk_group_presence.first_seen_at, last_active_at = CASE WHEN (NEW.revision = OLD.revision) THEN (SELECT value FROM _native_setting WHERE name = '__transaction_now') ELSE dingtalk_group_presence.last_active_at END, mention_count = dingtalk_group_presence.mention_count + CASE WHEN (NEW.revision = OLD.revision) THEN 1 ELSE 0 END, updated_at = (SELECT value FROM _native_setting WHERE name = '__transaction_now');
END;
