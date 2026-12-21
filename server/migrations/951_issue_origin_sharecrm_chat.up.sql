-- Record the ShareCRM origin widen under the filename this release ships.
--
-- Older releases used these full ledger keys for the same logical change.
-- The runner does not delete them, and the files must not come back: a
-- database that never recorded that exact string would execute them again,
-- and 649/657/661/665/673/674/681/682/683/684/685/686/695/696/697/698/703/704/711/712/732/733/735/736/743/744/754/755/756/757/758/762/763/764/765/766/767/768/769/770/771/772/773/774/775/776/777/778/779/780/781/782/783/784/785/786/787/788/789/790/791/792/793/794/795/796/797/798/799/800/801/802/803/804/805/806/807/808/809/814/815/816/817/818/819/820/821/824/825/826/827/828/829/830/831/832/833/834/835/836/837/838/839/840/841/842/858/859
-- are now different migrations.
--   649_issue_origin_sharecrm_chat / 650_issue_origin_sharecrm_chat_validate
--   657_issue_origin_sharecrm_chat / 658_issue_origin_sharecrm_chat_validate
--   661_issue_origin_sharecrm_chat / 662_issue_origin_sharecrm_chat_validate
--   665_issue_origin_sharecrm_chat / 666_issue_origin_sharecrm_chat_validate
--   673_issue_origin_sharecrm_chat / 674_issue_origin_sharecrm_chat_validate
--   681_issue_origin_sharecrm_chat / 682_issue_origin_sharecrm_chat_validate
--   683_issue_origin_sharecrm_chat / 684_issue_origin_sharecrm_chat_validate
--   685_issue_origin_sharecrm_chat / 686_issue_origin_sharecrm_chat_validate
--   695_issue_origin_sharecrm_chat / 696_issue_origin_sharecrm_chat_validate
--   697_issue_origin_sharecrm_chat / 698_issue_origin_sharecrm_chat_validate
--   703_issue_origin_sharecrm_chat / 704_issue_origin_sharecrm_chat_validate
--   711_issue_origin_sharecrm_chat / 712_issue_origin_sharecrm_chat_validate
--   732_issue_origin_sharecrm_chat / 733_issue_origin_sharecrm_chat_validate
--   735_issue_origin_sharecrm_chat / 736_issue_origin_sharecrm_chat_validate
--   743_issue_origin_sharecrm_chat / 744_issue_origin_sharecrm_chat_validate
--   754_issue_origin_sharecrm_chat / 755_issue_origin_sharecrm_chat_validate
--   756_issue_origin_sharecrm_chat / 757_issue_origin_sharecrm_chat_validate
--   757_issue_origin_sharecrm_chat / 758_issue_origin_sharecrm_chat_validate
--   762_issue_origin_sharecrm_chat / 763_issue_origin_sharecrm_chat_validate
--   763_issue_origin_sharecrm_chat / 764_issue_origin_sharecrm_chat_validate
--   764_issue_origin_sharecrm_chat / 765_issue_origin_sharecrm_chat_validate
--   779_issue_origin_sharecrm_chat / 780_issue_origin_sharecrm_chat_validate
--   781_issue_origin_sharecrm_chat / 782_issue_origin_sharecrm_chat_validate
--   782_issue_origin_sharecrm_chat / 783_issue_origin_sharecrm_chat_validate
--   783_issue_origin_sharecrm_chat / 784_issue_origin_sharecrm_chat_validate
--   786_issue_origin_sharecrm_chat / 787_issue_origin_sharecrm_chat_validate
--   791_issue_origin_sharecrm_chat / 792_issue_origin_sharecrm_chat_validate
--   795_issue_origin_sharecrm_chat / 796_issue_origin_sharecrm_chat_validate
--   807_issue_origin_sharecrm_chat / 808_issue_origin_sharecrm_chat_validate
--   808_issue_origin_sharecrm_chat / 809_issue_origin_sharecrm_chat_validate
--   814_issue_origin_sharecrm_chat / 815_issue_origin_sharecrm_chat_validate
--   816_issue_origin_sharecrm_chat / 817_issue_origin_sharecrm_chat_validate
--   819_issue_origin_sharecrm_chat / 820_issue_origin_sharecrm_chat_validate
--   820_issue_origin_sharecrm_chat / 821_issue_origin_sharecrm_chat_validate
--   824_issue_origin_sharecrm_chat / 825_issue_origin_sharecrm_chat_validate
--   833_issue_origin_sharecrm_chat / 834_issue_origin_sharecrm_chat_validate
--   839_issue_origin_sharecrm_chat / 840_issue_origin_sharecrm_chat_validate
--   843_issue_origin_sharecrm_chat / 844_issue_origin_sharecrm_chat_validate
--   858_issue_origin_sharecrm_chat / 859_issue_origin_sharecrm_chat_validate
--
-- 681/682 on upstream are project_folder and its name index. 683/684 are
-- entitlement_feature_attempt and its scope index. 685-694 are the docs
-- tables and their keys. 695/696 are inbox_item.returned_at and
-- idx_inbox_active_shown. 697/698 are autopilot_run.idempotency_key and
-- uq_autopilot_run_idempotency_key. 699 widens member and invitation roles
-- for guests. 700-702 are member_search_access and its primary key.
-- 703-707 are doc_comment, its primary key, and its doc and workspace
-- indexes. 708/709 build idx_attachment_workspace_size and drop
-- idx_attachment_workspace. 710 adds
-- autopilot_quota_period.rejection_notified_limit. 711/712 are
-- dashboard_range_view and uq_dashboard_range_view_scope. 713-717 are doc
-- collab state and revisions. 718 is the auto-archive prompt. 719-721 are
-- remote_app_connection and its indexes. 722 is the auto-archive
-- agent-trigger prompt. 723-727 are issue description collab. 728 is app
-- account requests. 729/730 move the remote app connection index to
-- workspace scope. 731 is skill_revision. 732-734 are
-- comment_idempotency_receipt, uq_comment_idempotency_receipt_key, and
-- idx_comment_idempotency_receipt_created. 735-742 add squad attribution on
-- task_usage_hourly: squad_id columns, the squad unique indexes, the
-- workspace/time index, the rollup pipeline, the legacy key drops, and the
-- rollback merge. 743-746 are issue_blocker, its unique and reverse indexes,
-- and the blocker rules. 747 is squad.handoff_mode. 748-751 are
-- app_tool_call_quota_period, its scope index, the quota columns, and the
-- workspace metered index. 752 records doc discussion runs. 753 builds
-- idx_agent_task_queue_doc. 754 replaces record_issue_stage_blockers so a
-- top-level insert skips the blocker graph. 755 recomputes
-- rollup_task_usage_hourly_window per hour key. 756 records
-- agent_task_queue.transcript_purged_at and transcript_purged_by. 757 stores
-- verification-code hashes and lockout rows. 758 builds
-- uq_verification_code_lockout_email concurrently. 759 adds sealed columns
-- for agent env, args, and MCP config. 760 creates data_encryption_key.
-- 761 adds agent.tool_details_visibility. 762 replaces
-- effective_issue_blocker so a manual sibling edge already ordered by stage
-- is the stage relation (762_issue_blocker_stage_covers_manual). 763 creates
-- workspace_object_purge so a deleted workspace's stored objects can be
-- removed after the delete commits (763_workspace_object_purge). 764
-- creates account_deletion and records user.deleted_at
-- (764_account_deletion). 765 builds uq_account_deletion_user. 766 builds
-- idx_account_deletion_due. 767 builds idx_agent_task_queue_cancelled_by.
-- 768 sets workspace.deletion_pending_at. 769 records
-- agent_task_queue.first_dispatched_at. 770-778 build the per-user indexes
-- account deletion uses: idx_task_token_user, idx_daemon_token_owner,
-- idx_cloud_agent_connection_owner, idx_issue_unread_user,
-- idx_pinned_item_user, idx_notification_preference_user,
-- idx_member_search_access_user, idx_plugin_storage_user_scope, and
-- idx_chat_pinned_agent_user. 779 adds comment.pinned_at, pinned_by_type,
-- and pinned_by_id, plus comment_pinned_consistency NOT VALID
-- (779_comment_pinned_at). 780 builds comment_issue_pinned_idx
-- concurrently (780_comment_issue_pinned_idx). 781 validates
-- comment_pinned_consistency (781_comment_pinned_at_validate). On a
-- database that already ran the earlier single-file 779, that constraint
-- is already valid and 781_comment_pinned_at_validate is a no-op. Those
-- filenames are not the previous ShareCRM pairs
-- 732_issue_origin_sharecrm_chat /
-- 733_issue_origin_sharecrm_chat_validate,
-- 735_issue_origin_sharecrm_chat /
-- 736_issue_origin_sharecrm_chat_validate,
-- 743_issue_origin_sharecrm_chat /
-- 744_issue_origin_sharecrm_chat_validate,
-- 754_issue_origin_sharecrm_chat /
-- 755_issue_origin_sharecrm_chat_validate,
-- 756_issue_origin_sharecrm_chat /
-- 757_issue_origin_sharecrm_chat_validate,
-- 757_issue_origin_sharecrm_chat /
-- 758_issue_origin_sharecrm_chat_validate,
-- 762_issue_origin_sharecrm_chat /
-- 763_issue_origin_sharecrm_chat_validate,
-- 763_issue_origin_sharecrm_chat /
-- 764_issue_origin_sharecrm_chat_validate,
-- 764_issue_origin_sharecrm_chat /
-- 765_issue_origin_sharecrm_chat_validate,
-- 779_issue_origin_sharecrm_chat /
-- 780_issue_origin_sharecrm_chat_validate,
-- 781_issue_origin_sharecrm_chat /
-- 782_issue_origin_sharecrm_chat_validate,
-- 782_issue_origin_sharecrm_chat /
-- 783_issue_origin_sharecrm_chat_validate,
-- 783_issue_origin_sharecrm_chat /
-- 784_issue_origin_sharecrm_chat_validate,
-- 786_issue_origin_sharecrm_chat /
-- 787_issue_origin_sharecrm_chat_validate,
-- 791_issue_origin_sharecrm_chat /
-- 792_issue_origin_sharecrm_chat_validate,
-- 795_issue_origin_sharecrm_chat /
-- 796_issue_origin_sharecrm_chat_validate,
-- 807_issue_origin_sharecrm_chat /
-- 808_issue_origin_sharecrm_chat_validate,
-- 808_issue_origin_sharecrm_chat /
-- 809_issue_origin_sharecrm_chat_validate,
-- 814_issue_origin_sharecrm_chat /
-- 815_issue_origin_sharecrm_chat_validate,
-- 816_issue_origin_sharecrm_chat /
-- 817_issue_origin_sharecrm_chat_validate,
-- 819_issue_origin_sharecrm_chat /
-- 820_issue_origin_sharecrm_chat_validate, or
-- 820_issue_origin_sharecrm_chat /
-- 821_issue_origin_sharecrm_chat_validate, or
-- 824_issue_origin_sharecrm_chat /
-- 825_issue_origin_sharecrm_chat_validate, or
-- 833_issue_origin_sharecrm_chat /
-- 834_issue_origin_sharecrm_chat_validate, or
-- 839_issue_origin_sharecrm_chat /
-- 840_issue_origin_sharecrm_chat_validate, or
-- 843_issue_origin_sharecrm_chat /
-- 844_issue_origin_sharecrm_chat_validate, or
-- 858_issue_origin_sharecrm_chat /
-- 859_issue_origin_sharecrm_chat_validate.
-- A database that already recorded the ShareCRM filenames above still runs
-- this file, and it still runs 732-778 plus 779_comment_pinned_at,
-- 780_comment_issue_pinned_idx, 781_comment_pinned_at_validate,
-- 782_doc_position, 783_project_folder_parent,
-- 784_project_folder_parent_name_idx,
-- 785_project_folder_drop_workspace_name_idx, 786_issue_notify_cursor,
-- 787_issue_notify_cursor_pending_idx,
-- 788_issue_notify_cursor_workspace_idx,
-- 789_agent_task_queue_agent_active_index,
-- 790_agent_task_queue_status_statistics, 791_doc_visibility,
-- 792_doc_owner_idx, 793_doc_folder_owner_idx,
-- 794_user_git_identity, 795_personal_access_token_scopes,
-- 796_mcp_oauth_tables, 797_mcp_oauth_token_hash_idx,
-- 798_mcp_oauth_token_grant_idx, 799_mcp_oauth_grant_user_idx,
-- 800_mcp_oauth_grant_workspace_idx, 801_mcp_oauth_token_workspace_idx,
-- 802_mcp_oauth_auth_code_expires_idx, 803_comment_actor_source,
-- 804_mcp_call_log, 805_mcp_call_log_ws_user_created_idx,
-- 806_mcp_call_log_created_at_idx,
-- 807_mcp_call_log_ws_created_idx,
-- 808_personal_access_token_workspace_idx,
-- 809_mcp_oauth_auth_code_workspace_idx,
-- 810_mcp_oauth_auth_code_user_idx, 811_mcp_oauth_token_user_idx,
-- 812_mcp_oauth_grant_user_id_idx, and
-- 813_mcp_call_log_user_idx: the ledger key is the whole
-- filename, not the numeric prefix. The retired 779/780, 781/782, 782/783,
-- 783/784, 786/787, 791/792, 795/796, 807/808, 808/809, 814/815, 816/817, 819/820, 820/821, 824/825, 833/834, and 839/840 ShareCRM files are not on disk, so they do not run
-- again.
-- 782_doc_position adds doc.position and doc_folder.position.
-- 783_project_folder_parent adds project_folder.parent_id.
-- 784_project_folder_parent_name_idx builds uq_project_folder_parent_name.
-- 785_project_folder_drop_workspace_name_idx drops
-- uq_project_folder_workspace_name. 786_issue_notify_cursor records
-- per-issue agent turn notification settlement. 787 builds
-- idx_issue_notify_cursor_pending_since. 788 builds
-- idx_issue_notify_cursor_workspace_id. 789 builds
-- idx_agent_task_queue_agent_active. 790 raises the ANALYZE sample on
-- agent_task_queue. 791_doc_visibility adds doc and doc_folder visibility
-- and owner_id. 792 builds doc_owner_private_idx. 793 builds
-- doc_folder_owner_private_idx. 794 records user GitHub and git identity
-- columns. 795_personal_access_token_scopes adds optional token scopes and
-- workspace_id. 796_mcp_oauth_tables creates the MCP OAuth client, code,
-- grant, and token tables. 797-802 build their token, grant, and auth-code
-- indexes. 803_comment_actor_source adds comment.actor_source and
-- actor_source_label. 804_mcp_call_log records MCP tool calls. 805 builds
-- idx_mcp_call_log_ws_user_created. 806 builds idx_mcp_call_log_created_at.
-- 807 builds idx_mcp_call_log_ws_created
-- (807_mcp_call_log_ws_created_idx). 808 builds
-- idx_personal_access_token_workspace
-- (808_personal_access_token_workspace_idx). 809 builds
-- idx_mcp_oauth_auth_code_workspace
-- (809_mcp_oauth_auth_code_workspace_idx). 810 builds
-- idx_mcp_oauth_auth_code_user (810_mcp_oauth_auth_code_user_idx).
-- 811 builds idx_mcp_oauth_token_user (811_mcp_oauth_token_user_idx).
-- 812 builds idx_mcp_oauth_grant_user_id
-- (812_mcp_oauth_grant_user_id_idx). 813 builds idx_mcp_call_log_user
-- (813_mcp_call_log_user_idx).
-- Those filenames are not this pair, and they are not
-- 786_issue_origin_sharecrm_chat /
-- 787_issue_origin_sharecrm_chat_validate,
-- 791_issue_origin_sharecrm_chat /
-- 792_issue_origin_sharecrm_chat_validate,
-- 795_issue_origin_sharecrm_chat /
-- 796_issue_origin_sharecrm_chat_validate,
-- 807_issue_origin_sharecrm_chat /
-- 808_issue_origin_sharecrm_chat_validate,
-- 808_issue_origin_sharecrm_chat /
-- 809_issue_origin_sharecrm_chat_validate,
-- 814_issue_origin_sharecrm_chat /
-- 815_issue_origin_sharecrm_chat_validate,
-- 816_issue_origin_sharecrm_chat /
-- 817_issue_origin_sharecrm_chat_validate,
-- 819_issue_origin_sharecrm_chat /
-- 820_issue_origin_sharecrm_chat_validate, or
-- 820_issue_origin_sharecrm_chat /
-- 821_issue_origin_sharecrm_chat_validate, or
-- 824_issue_origin_sharecrm_chat /
-- 825_issue_origin_sharecrm_chat_validate, or
-- 833_issue_origin_sharecrm_chat /
-- 834_issue_origin_sharecrm_chat_validate, or
-- 839_issue_origin_sharecrm_chat /
-- 840_issue_origin_sharecrm_chat_validate.
-- 814 creates lark_app_connection (814_lark_app_connection). 815 builds
-- uq_lark_app_connection_owner_ws concurrently
-- (815_lark_app_connection_owner_ws_idx). 816 builds
-- idx_channel_chat_session_binding_chat
-- (816_channel_chat_session_binding_chat_idx). 817 builds
-- idx_lark_app_connection_workspace
-- (817_lark_app_connection_workspace_idx). 818 adds
-- lark_app_connection.auth_version
-- (818_lark_app_connection_auth_version). 819 creates cli_login_code
-- (819_cli_login_code). 820 builds idx_issue_wakeup_pr_conflicts_issue
-- (820_issue_wakeup_pr_conflicts_index). 821 replaces
-- rollup_task_usage_hourly_window so each dirty hour is read from that
-- hour's task_usage rows
-- (821_task_usage_hourly_rollup_hour_range). 822 builds
-- idx_github_pull_request_open_draft (822_github_pr_open_draft_idx).
-- 823 builds idx_github_pull_request_check_run_incomplete
-- (823_github_pr_check_run_incomplete_idx). 824 builds
-- agent_workspace_active_name_unique
-- (824_agent_active_name_unique_idx). 825 drops
-- agent_workspace_name_unique
-- (825_agent_drop_name_unique_constraint). 826 is the forward no-op whose
-- down rebuilds that unique index
-- (826_agent_name_unique_rollback_idx). 827 adds
-- cli_login_code.consumed_at (827_cli_login_code_consumed_at). 828 builds
-- idx_cli_login_code_challenge (828_cli_login_code_challenge_idx). 829
-- builds idx_cli_login_code_user (829_cli_login_code_user_idx). 830 builds
-- idx_cli_login_code_unredeemed_expires
-- (830_cli_login_code_unredeemed_expires_idx). 831 builds
-- idx_cli_login_code_consumed (831_cli_login_code_consumed_idx). 832 builds
-- idx_activity_log_status_changed
-- (832_activity_log_status_changed_idx). Those filenames are not
-- 814_issue_origin_sharecrm_chat /
-- 815_issue_origin_sharecrm_chat_validate,
-- 816_issue_origin_sharecrm_chat /
-- 817_issue_origin_sharecrm_chat_validate,
-- 819_issue_origin_sharecrm_chat /
-- 820_issue_origin_sharecrm_chat_validate, or
-- 820_issue_origin_sharecrm_chat /
-- 821_issue_origin_sharecrm_chat_validate, or
-- 824_issue_origin_sharecrm_chat /
-- 825_issue_origin_sharecrm_chat_validate, or
-- 833_issue_origin_sharecrm_chat /
-- 834_issue_origin_sharecrm_chat_validate, or
-- 839_issue_origin_sharecrm_chat /
-- 840_issue_origin_sharecrm_chat_validate. A database that already recorded
-- the retired ShareCRM filenames still runs the Lark files, the
-- channel-binding index, 819_cli_login_code, 820-823, and 824-838: the
-- ledger key is the whole filename, not the numeric prefix. A database
-- that already recorded 824_issue_origin_sharecrm_chat /
-- 825_issue_origin_sharecrm_chat_validate still runs
-- 824_agent_active_name_unique_idx,
-- 825_agent_drop_name_unique_constraint,
-- 826_agent_name_unique_rollback_idx, 827_cli_login_code_consumed_at,
-- 828_cli_login_code_challenge_idx, 829_cli_login_code_user_idx,
-- 830_cli_login_code_unredeemed_expires_idx,
-- 831_cli_login_code_consumed_idx, and
-- 832_activity_log_status_changed_idx.
-- 833 builds idx_task_supplement_capability_issue
-- (833_task_supplement_capability_issue_idx). 834 builds
-- idx_task_supplement_issue (834_task_supplement_issue_idx). 835 builds
-- idx_issue_unread_issue (835_issue_unread_issue_idx). 836 builds
-- idx_issue_child_event_child (836_issue_child_event_child_idx). 837
-- builds idx_issue_child_event_parent (837_issue_child_event_parent_idx).
-- 838 builds idx_task_usage_task_covering
-- (838_task_usage_task_covering_idx). Those filenames are not
-- 833_issue_origin_sharecrm_chat /
-- 834_issue_origin_sharecrm_chat_validate, or
-- 839_issue_origin_sharecrm_chat /
-- 840_issue_origin_sharecrm_chat_validate. A database that already
-- recorded 833_issue_origin_sharecrm_chat /
-- 834_issue_origin_sharecrm_chat_validate still runs
-- 833_task_supplement_capability_issue_idx,
-- 834_task_supplement_issue_idx, 835_issue_unread_issue_idx,
-- 836_issue_child_event_child_idx, 837_issue_child_event_parent_idx, and
-- 838_task_usage_task_covering_idx.
-- 839 adds comment.question, question_answer, question_answered_at, and
-- question_answer_comment_id (839_comment_agent_question). 840 builds
-- idx_comment_delegated_failure_unsettled_task
-- (840_comment_delegated_failure_unsettled_task_idx). 841 adds
-- skill.visibility and skill.visible_to (841_skill_visibility). 842 adds
-- issue_status.parks_agent and parks_agent_disabled_at
-- (842_issue_status_parks_agent). Those filenames are not
-- 839_issue_origin_sharecrm_chat /
-- 840_issue_origin_sharecrm_chat_validate, or
-- 843_issue_origin_sharecrm_chat /
-- 844_issue_origin_sharecrm_chat_validate. A database that already
-- recorded 839_issue_origin_sharecrm_chat /
-- 840_issue_origin_sharecrm_chat_validate still runs
-- 839_comment_agent_question,
-- 840_comment_delegated_failure_unsettled_task_idx,
-- 841_skill_visibility, and 842_issue_status_parks_agent.
-- 848 creates comment_delivery_obligation
-- (848_comment_delivery_obligation). 849 builds
-- uq_comment_delivery_obligation_target
-- (849_comment_delivery_obligation_unique_idx). 850 builds
-- idx_comment_delivery_obligation_due
-- (850_comment_delivery_obligation_due_idx). 851 builds
-- idx_runtime_rate_limit_workspace_id
-- (851_runtime_rate_limit_workspace_idx). 852 adds
-- autopilot_trigger.schedule_changed_at
-- (852_autopilot_schedule_changed_at). 853 makes
-- issue_status.parks_agent nullable
-- (853_issue_status_parks_agent_nullable). 856 builds
-- idx_comment_delivery_obligation_workspace_issue
-- (856_comment_delivery_obligation_workspace_issue_idx). 857 builds
-- idx_comment_delivery_obligation_agent
-- (857_comment_delivery_obligation_agent_idx). Those filenames are not
-- 843_issue_origin_sharecrm_chat /
-- 844_issue_origin_sharecrm_chat_validate, or
-- 858_issue_origin_sharecrm_chat /
-- 859_issue_origin_sharecrm_chat_validate. A database that already
-- recorded 843_issue_origin_sharecrm_chat /
-- 844_issue_origin_sharecrm_chat_validate still runs 848-857 and this
-- file: the ledger key is the whole filename.
-- 858 creates secret_finding (858_secret_scan). 859 builds
-- uq_secret_finding_comment_fingerprint
-- (859_secret_finding_comment_fingerprint_idx). 860 builds
-- idx_secret_finding_workspace_status
-- (860_secret_finding_workspace_status_idx). 861 builds
-- idx_secret_finding_issue (861_secret_finding_issue_idx). 862 drops the
-- redundant task_usage task_id index
-- (862_drop_redundant_task_usage_task_id_index). 868-873 add the
-- attachment issue/workspace index, drop unused attachment and trigram
-- indexes, and index archived inbox items by issue. 885-905 drop unused
-- indexes and add feedback and invitation workspace indexes. 906 drops
-- autopilot trigger foreign keys. 907 batches the hourly usage rollup.
-- 908-950 drop remaining workspace, user, and teardown-only foreign keys.
-- Those filenames are not 858_issue_origin_sharecrm_chat /
-- 859_issue_origin_sharecrm_chat_validate. A database that already
-- recorded 858_issue_origin_sharecrm_chat /
-- 859_issue_origin_sharecrm_chat_validate still runs 858-950 and this
-- file: the ledger key is the whole filename. This release ships the
-- widen as 951_issue_origin_sharecrm_chat.
-- When weixin_chat and sharecrm_chat are already allowed, including when a
-- retired widen left the check NOT VALID, this file returns without another
-- catalog swap. Migration 952 validates.
--
-- 667/668 on this fork already union sharecrm_chat in, including on a
-- database whose 667 committed before that repair existed (668 reads the
-- rows and puts the value back). This file is then a catalog no-op: it
-- does not take ACCESS EXCLUSIVE and does not schedule another scan.
-- A database that already validated upstream 667/668 (no sharecrm_chat)
-- still widens here. No table scan in this file.
DO $$
DECLARE
  def text;
  members text[];
  item text;
  list text;
  required text[] := ARRAY['weixin_chat', 'sharecrm_chat'];
BEGIN
  SELECT pg_get_constraintdef(c.oid)
    INTO def
  FROM pg_constraint c
  WHERE c.conrelid = to_regclass('issue')
    AND c.conname = 'issue_origin_type_check';
  IF def IS NULL OR position('origin_type' IN def) = 0 THEN
    RAISE EXCEPTION 'issue_origin_type_check missing or unexpected: %', def;
  END IF;

  SELECT COALESCE(array_agg(replace(m[1], '''''', '''') ORDER BY ord), ARRAY[]::text[])
    INTO members
  FROM regexp_matches(def, '''((?:[^'']|'''')*)''', 'g') WITH ORDINALITY AS match(m, ord);
  IF members IS NULL OR cardinality(members) = 0 THEN
    RAISE EXCEPTION 'could not read origin values from %', def;
  END IF;

  IF 'weixin_chat' = ANY(members) AND 'sharecrm_chat' = ANY(members) THEN
    RAISE NOTICE 'migration report: origin check already allows weixin_chat and sharecrm_chat';
    RETURN;
  END IF;

  FOREACH item IN ARRAY required LOOP
    IF NOT item = ANY(members) THEN
      members := array_append(members, item);
    END IF;
  END LOOP;

  SELECT string_agg(quote_literal(v), ', ' ORDER BY ord)
    INTO list
  FROM unnest(members) WITH ORDINALITY AS u(v, ord);
  EXECUTE 'ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_origin_type_check';
  EXECUTE 'ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check CHECK (origin_type IN (' || list || ')) NOT VALID';
  RAISE NOTICE 'migration report: widened issue origin check without dropping existing origins';
END $$;
