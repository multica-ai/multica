package migrations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// historicalShareCRMOriginVersions are ledger keys already applied by older
// ShareCRM releases. The runner stores the full filename, so these strings
// are not 900001/900002. 819 creates cli_login_code. 820 builds idx_issue_wakeup_pr_conflicts_issue. 821 recomputes each dirty usage hour from that hour's task_usage rows. 822 indexes open and draft pull requests. 823 indexes incomplete check runs. 824 builds agent_workspace_active_name_unique. 825 drops agent_workspace_name_unique. 826 is that constraint's rollback index. 827 adds cli_login_code.consumed_at. 828-831 index cli_login_code. 832 builds idx_activity_log_status_changed. 833 builds idx_task_supplement_capability_issue. 834 builds idx_task_supplement_issue. 835 builds idx_issue_unread_issue. 836 builds idx_issue_child_event_child. 837 builds idx_issue_child_event_parent. 838 builds idx_task_usage_task_covering. 839 adds comment question columns (839_comment_agent_question). 840 builds idx_comment_delegated_failure_unsettled_task (840_comment_delegated_failure_unsettled_task_idx). 841 adds skill.visibility and skill.visible_to (841_skill_visibility). 842 adds issue_status.parks_agent and parks_agent_disabled_at (842_issue_status_parks_agent). 816 builds idx_channel_chat_session_binding_chat.
// 817 builds idx_lark_app_connection_workspace. 818 adds
// lark_app_connection.auth_version. 814/815 are upstream lark_app_connection and its
// owner/workspace index. The files must not return: a database that never recorded
// that exact key would execute them again, and those numbers now belong to
// other migrations. 807 is upstream's mcp call-log workspace index. 808-813
// are upstream's personal access token and MCP cleanup indexes. 681/682 are upstream's project_folder migrations.
// 683/684 are upstream's entitlement_feature_attempt migrations.
// 685-694 are upstream's docs tables and indexes. 695/696 are upstream's
// inbox returned_at column and active-shown index. 697/698 are upstream's
// autopilot_run idempotency key and its unique index. 703-707 are
// doc_comment and its keys. 708/709 are the attachment workspace size index
// and the drop of idx_attachment_workspace. 710 adds
// autopilot_quota_period.rejection_notified_limit. 711/712 are
// dashboard_range_view and its scope index. 713-731 are doc collab, inbox
// auto-archive, remote apps, issue-description collab, and skill revisions.
// 732-734 are comment_idempotency_receipt and its indexes. 735-742 are
// task_usage_hourly squad attribution. 743-746 are issue blockers. 747 is
// squad.handoff_mode. 748-751 are app tool-call quota. 752/753 record doc
// discussion runs and idx_agent_task_queue_doc. 754 skips blocker checks on
// a top-level issue insert. 755 recomputes hourly usage rollups per hour
// key. 756 records transcript_purged_at and transcript_purged_by.
// 757 stores verification-code hashes and lockout rows. 758 builds
// uq_verification_code_lockout_email. 759 adds sealed agent-secret columns.
// 760 creates data_encryption_key. 761 adds agent.tool_details_visibility.
// 762 replaces effective_issue_blocker so a manual sibling edge already
// ordered by stage is the stage relation. 763 creates workspace_object_purge
// for a deleted workspace's stored objects. 764-766 are account deletion
// and its indexes. 767 indexes cancelled tasks by canceller. 768 sets
// workspace.deletion_pending_at. 769 records
// agent_task_queue.first_dispatched_at. 770-778 index the per-user rows
// account deletion deletes. 779 adds comment.pinned_at, pinned_by_type,
// and pinned_by_id NOT VALID. 780 builds comment_issue_pinned_idx.
// 781 validates comment_pinned_consistency
// (781_comment_pinned_at_validate). On a database that already ran the
// earlier single-file 779, that constraint is already valid and 781 is a
// no-op. 782 adds doc.position and doc_folder.position
// (782_doc_position). 783 adds project_folder.parent_id
// (783_project_folder_parent). 784 builds uq_project_folder_parent_name
// (784_project_folder_parent_name_idx). 785 drops
// uq_project_folder_workspace_name
// (785_project_folder_drop_workspace_name_idx). 786 creates
// issue_notify_cursor (786_issue_notify_cursor). 787 builds
// idx_issue_notify_cursor_pending_since
// (787_issue_notify_cursor_pending_idx). 788 builds
// idx_issue_notify_cursor_workspace_id
// (788_issue_notify_cursor_workspace_idx). 789 builds
// idx_agent_task_queue_agent_active
// (789_agent_task_queue_agent_active_index). 790 raises the ANALYZE
// sample on agent_task_queue.status
// (790_agent_task_queue_status_statistics). 791 adds doc and doc_folder
// visibility and owner_id (791_doc_visibility). 792 builds
// doc_owner_private_idx (792_doc_owner_idx). 793 builds
// doc_folder_owner_private_idx (793_doc_folder_owner_idx). 794 records
// user github_user_id, github_login, git_name, and git_email
// (794_user_git_identity). 795 adds personal_access_token scopes and
// workspace_id (795_personal_access_token_scopes). 796 creates the MCP
// OAuth tables (796_mcp_oauth_tables). 797-802 index those tokens, grants,
// and auth codes. 803 adds comment.actor_source and actor_source_label
// (803_comment_actor_source). 804 creates mcp_call_log (804_mcp_call_log).
// 805/806 index mcp_call_log by workspace/user/created_at and by created_at.
// 807 builds idx_mcp_call_log_ws_created (807_mcp_call_log_ws_created_idx).
// 808 builds idx_personal_access_token_workspace
// (808_personal_access_token_workspace_idx). 809-813 build the MCP auth-code,
// token, grant, and call-log cleanup indexes.
// 685/686, 695/696, 697/698,
// 703/704, 711/712, 732/733, 735/736, 743/744, 754/755, 756/757, 757/758,
// 762/763, 763/764, 764/765, 779/780, 781/782, 782/783, 783/784, 786/787,
// 791/792, 795/796, 807/808, 808/809, 814/815, 816/817, 819/820, 820/821, 824/825, 833/834, 839/840, 843/844, 858/859, 951/952, 966/967, 984/985, 989/990, 993/994, 1036/1037, and 1046/1047 below are previous fork ShareCRM origin filenames.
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

func TestHistoricalShareCRMOriginFilesStayRetired(t *testing.T) {
	dir := realMigrationsDir(t)
	recorded := readMigrationFile(t, "900001_issue_origin_sharecrm_chat.up.sql")
	for _, version := range historicalShareCRMOriginVersions {
		for _, suffix := range []string{".up.sql", ".down.sql"} {
			path := filepath.Join(dir, version+suffix)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("retired migration %s must not be on disk", version+suffix)
			}
		}
		if !strings.Contains(recorded, version) {
			t.Errorf("900001 up migration must name retired ledger key %s", version)
		}
	}
}

func TestIssueOriginRepairDoesNotValidateInsideTheExclusiveSwap(t *testing.T) {
	up667 := readMigrationFile(t, "667_issue_origin_weixin_chat.up.sql")
	up703 := readMigrationFile(t, "900001_issue_origin_sharecrm_chat.up.sql")
	up668 := readMigrationFile(t, "668_issue_origin_weixin_chat_validate.up.sql")
	for _, sql := range []string{up667, up703} {
		if strings.Contains(sql, "VALIDATE CONSTRAINT") || strings.Contains(sql, "COMMIT") {
			t.Fatal("widen migrations must only swap the check; validation is a later file")
		}
	}
	commit := strings.Index(up668, "\nCOMMIT;")
	validate := strings.Index(up668, "VALIDATE CONSTRAINT")
	if commit < 0 || validate < 0 || commit > validate {
		t.Fatal("668 must COMMIT the origin repair before VALIDATE so the scan does not hold ACCESS EXCLUSIVE")
	}
	if !strings.Contains(up668, "DISTINCT origin_type") {
		t.Fatal("668 must read existing origin values before validating a check that dropped them")
	}
	for _, name := range []string{
		"667_issue_origin_weixin_chat.down.sql",
		"900001_issue_origin_sharecrm_chat.down.sql",
	} {
		sql := readMigrationFile(t, name)
		if strings.Contains(sql, "COMMIT") {
			t.Fatalf("%s must keep the narrowing and VALIDATE in one transaction", name)
		}
		if !strings.Contains(sql, "VALIDATE CONSTRAINT") {
			t.Fatalf("%s must fail closed with VALIDATE while rows of the removed origin remain", name)
		}
	}
}

func TestRuntimeRateLimitRenumberKeepsPublishedWeixinMigration(t *testing.T) {
	dir := realMigrationsDir(t)
	if _, err := os.Stat(filepath.Join(dir, "665_weixin_state.up.sql")); err != nil {
		t.Fatalf("665_weixin_state.up.sql must stay at its published name: %v", err)
	}
	weixin := readMigrationFile(t, "665_weixin_state.up.sql")
	if strings.Contains(weixin, "IF NOT EXISTS") {
		t.Fatal("665_weixin_state is not idempotent; do not re-run it under a new filename")
	}
	for _, name := range []string{"665_runtime_rate_limit", "675_runtime_rate_limit"} {
		for _, suffix := range []string{".up.sql", ".down.sql"} {
			if _, err := os.Stat(filepath.Join(dir, name+suffix)); !os.IsNotExist(err) {
				t.Fatalf("%s%s must not return; 665 is weixin_state and 675 is chat_wakeup", name, suffix)
			}
		}
	}
	up := readMigrationFile(t, "673_runtime_rate_limit.up.sql")
	if !strings.Contains(up, "CREATE TABLE IF NOT EXISTS runtime_rate_limit") {
		t.Fatal("673_runtime_rate_limit must leave an existing table in place for 665_runtime_rate_limit and 675_runtime_rate_limit")
	}
	if !strings.Contains(up, "675_runtime_rate_limit") || !strings.Contains(up, "665_runtime_rate_limit") {
		t.Fatal("673_runtime_rate_limit must name the retired ledger keys so they are not republished")
	}
	if strings.Contains(up, "CREATE INDEX CONCURRENTLY") {
		t.Fatal("673_runtime_rate_limit does not build an index concurrently")
	}
}
