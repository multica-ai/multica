package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func contextReceiptFixture(t *testing.T, label ...string) (issueID, taskID string) {
	t.Helper()
	name := "context-receipt " + strings.Join(label, " ")
	runtimeID := dbfx.Runtime(t, name+" runtime")
	agentID := dbfx.Agent(t, name+" agent", runtimeID)
	issueID = dbfx.Issue(t, name+" issue")
	taskID = dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID, "status": "running"})
	dbfx.Cleanup(t, `DELETE FROM task_context_receipt WHERE task_id = $1`, taskID)
	return issueID, taskID
}

func sampleContextReceipt() map[string]any {
	return map[string]any{
		"schema_version":  1,
		"runtime":         "kiro",
		"runtime_version": "2.34.0",
		"model":           "claude-opus",
		"prompt_bytes":    2640,
		"brief_bytes":     19022,
		"brief_delivery":  "file",
		"resumed_session": true,
		"mcp_servers":     []string{"github"},
		"sources": []map[string]any{
			{"kind": "runtime_brief", "bytes": 19022, "sha256": "cdc096ed0000", "delivery": "file", "path": "AGENTS.md", "load": "verified_other_version", "verified_version": "2.13.0"},
			{"kind": "skill", "name": "pr-review", "bytes": 19412, "sha256": "e07c21000000", "delivery": "file", "path": ".kiro/skills/pr-review/SKILL.md", "load": "unverified"},
		},
		// A field this server does not know must not reach the column.
		"content": "the full brief text",
	}
}

func reportContextReceipt(t *testing.T, taskID string, receipt any) *testutil.Response {
	t.Helper()
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/context-receipt",
		map[string]any{"receipt": receipt}), "taskId", taskID)
	return testutil.Call(t, testHandler.ReportTaskContextReceipt, req)
}

type contextReceiptResponse struct {
	Receipt    *contextReceipt `json:"receipt"`
	RecordedAt string          `json:"recorded_at"`
}

func getContextReceipt(t *testing.T, taskID, userID string) *testutil.Response {
	t.Helper()
	req := withURLParam(asUser(newRequest(http.MethodGet, "/api/tasks/"+taskID+"/context-receipt", nil), userID), "taskId", taskID)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{}))
	return testutil.Call(t, testHandler.GetTaskContextReceipt, req)
}

func TestTaskContextReceipt_ReportThenRead(t *testing.T) {
	issueID, taskID := contextReceiptFixture(t)

	// Before the daemon reports, the reader gets an explicit null.
	var empty contextReceiptResponse
	getContextReceipt(t, taskID, testUserID).Want(http.StatusOK).JSON(&empty)
	if empty.Receipt != nil {
		t.Fatalf("receipt before report = %+v, want null", empty.Receipt)
	}

	reportContextReceipt(t, taskID, sampleContextReceipt()).Want(http.StatusNoContent)

	var got contextReceiptResponse
	getContextReceipt(t, taskID, testUserID).Want(http.StatusOK).JSON(&got)
	if got.Receipt == nil || got.Receipt.Runtime != "kiro" || len(got.Receipt.Sources) != 2 || got.RecordedAt == "" {
		t.Fatalf("receipt = %+v recorded_at=%q", got.Receipt, got.RecordedAt)
	}
	if s := got.Receipt.Sources[0]; s.Load != "verified_other_version" || s.VerifiedVersion != "2.13.0" || s.Path != "AGENTS.md" {
		t.Fatalf("brief row = %+v", s)
	}

	var stored string
	if err := testPool.QueryRow(context.Background(),
		`SELECT receipt::text FROM task_context_receipt WHERE task_id = $1 AND issue_id = $2`, taskID, issueID,
	).Scan(&stored); err != nil {
		t.Fatalf("load stored receipt: %v", err)
	}
	if strings.Contains(stored, "the full brief text") {
		t.Fatalf("unknown field reached storage: %s", stored)
	}

	// A re-report (the fresh-session retry) replaces the receipt in place.
	retry := sampleContextReceipt()
	retry["resumed_session"] = false
	retry["fresh_retry"] = true
	reportContextReceipt(t, taskID, retry).Want(http.StatusNoContent)
	getContextReceipt(t, taskID, testUserID).Want(http.StatusOK).JSON(&got)
	if got.Receipt.ResumedSession || !got.Receipt.FreshRetry {
		t.Fatalf("retry receipt = %+v", got.Receipt)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_context_receipt WHERE task_id = $1`, taskID); n != 1 {
		t.Fatalf("rows after re-report = %d, want 1", n)
	}
}

func TestTaskContextReceipt_RejectsMalformed(t *testing.T) {
	_, taskID := contextReceiptFixture(t)

	noRuntime := sampleContextReceipt()
	delete(noRuntime, "runtime")
	reportContextReceipt(t, taskID, noRuntime).Want(http.StatusBadRequest)

	tooLong := sampleContextReceipt()
	tooLong["model"] = strings.Repeat("m", maxContextReceiptString+1)
	reportContextReceipt(t, taskID, tooLong).Want(http.StatusBadRequest)

	negative := sampleContextReceipt()
	negative["sources"] = []map[string]any{{"kind": "skill", "bytes": -1, "delivery": "file", "load": "unverified"}}
	reportContextReceipt(t, taskID, negative).Want(http.StatusBadRequest)

	for _, key := range []string{"skill_id", "revision_id"} {
		bad := sampleContextReceipt()
		source := bad["sources"].([]map[string]any)[1]
		source["skill_id"], source["revision_id"], source["skill_version"] = taskID, taskID, 1
		source[key] = "not-a-uuid"
		reportContextReceipt(t, taskID, bad).Want(http.StatusBadRequest)
	}

	reportContextReceipt(t, taskID, nil).Want(http.StatusBadRequest)

	if n := dbfx.Count(t, `SELECT count(*) FROM task_context_receipt WHERE task_id = $1`, taskID); n != 0 {
		t.Fatalf("rejected receipts stored %d rows", n)
	}
}

func TestTaskContextReceipt_OtherWorkspaceDaemonCannotReport(t *testing.T) {
	_, taskID := contextReceiptFixture(t)
	req := withURLParam(newDaemonTokenRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/context-receipt",
		map[string]any{"receipt": sampleContextReceipt()},
		"00000000-0000-0000-0000-000000000000", "attacker-daemon"), "taskId", taskID)
	testutil.Call(t, testHandler.ReportTaskContextReceipt, req).Want(http.StatusNotFound)
	if n := dbfx.Count(t, `SELECT count(*) FROM task_context_receipt WHERE task_id = $1`, taskID); n != 0 {
		t.Fatalf("foreign daemon stored %d rows", n)
	}
}

// The receipt is readable exactly where the run's transcript is: a member who
// cannot see the private project gets the same 404 as for a missing task.
func TestTaskContextReceipt_FollowsRunVisibility(t *testing.T) {
	f := newPrivateProjectFixture(t)
	agentID := seededHandlerTestAgent(t)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": f.secretIssue, "runtime_id": testRuntimeID})
	dbfx.Cleanup(t, `DELETE FROM task_context_receipt WHERE task_id = $1`, taskID)
	reportContextReceipt(t, taskID, sampleContextReceipt()).Want(http.StatusNoContent)

	getContextReceipt(t, taskID, f.outsider).Want(http.StatusNotFound)
	var got contextReceiptResponse
	getContextReceipt(t, taskID, f.insider).Want(http.StatusOK).JSON(&got)
	if got.Receipt == nil {
		t.Fatal("insider should read the receipt")
	}
}

func TestTaskContextReceipt_RemovedWithIssueAndTaskBatch(t *testing.T) {
	issueID, taskID := contextReceiptFixture(t)
	reportContextReceipt(t, taskID, sampleContextReceipt()).Want(http.StatusNoContent)
	if err := testHandler.Queries.DeleteIssue(context.Background(), db.DeleteIssueParams{
		ID: parseUUID(issueID), WorkspaceID: parseUUID(testWorkspaceID),
	}); err != nil {
		t.Fatalf("delete issue: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_context_receipt WHERE task_id = $1`, taskID); n != 0 {
		t.Fatalf("receipt survived issue deletion (%d rows)", n)
	}

	_, batchTask := contextReceiptFixture(t, "batch")
	reportContextReceipt(t, batchTask, sampleContextReceipt()).Want(http.StatusNoContent)
	if err := testHandler.Queries.DeleteTaskBatch(context.Background(), []pgtype.UUID{parseUUID(batchTask)}); err != nil {
		t.Fatalf("delete task batch: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_context_receipt WHERE task_id = $1`, batchTask); n != 0 {
		t.Fatalf("receipt survived task batch deletion (%d rows)", n)
	}
}

// Encoded body sanity: the reader sees mcp_servers / sources as arrays even
// when the daemon omitted them.
func TestTaskContextReceipt_NormalizesEmptyLists(t *testing.T) {
	_, taskID := contextReceiptFixture(t)
	reportContextReceipt(t, taskID, map[string]any{"schema_version": 1, "runtime": "claude"}).Want(http.StatusNoContent)
	rec := getContextReceipt(t, taskID, testUserID).Want(http.StatusOK)
	var raw struct {
		Receipt map[string]json.RawMessage `json:"receipt"`
	}
	rec.JSON(&raw)
	if string(raw.Receipt["mcp_servers"]) != "[]" || string(raw.Receipt["sources"]) != "[]" {
		t.Fatalf("receipt lists = mcp %s sources %s", raw.Receipt["mcp_servers"], raw.Receipt["sources"])
	}
}

func TestTaskContextReceipt_IdentifiesDeliveredSkillVersion(t *testing.T) {
	_, taskID := contextReceiptFixture(t, "version")
	skill := createVersionTestSkill(t, "receipt-history", nil)
	v1 := listVersions(t, skill.ID)[0]
	receipt := sampleContextReceipt()
	source := receipt["sources"].([]map[string]any)[1]
	source["name"] = skill.Name
	source["skill_id"], source["revision_id"], source["skill_version"] = skill.ID, v1.ID, v1.Version
	source["content"] = "private skill body"
	// History may have moved on by the time the daemon reports.
	updateSkillForVersionTest(t, skill.ID, UpdateSkillRequest{Content: strPtr("new body")})
	reportContextReceipt(t, taskID, receipt).Want(http.StatusNoContent)
	var got struct {
		Receipt struct {
			Sources []map[string]any `json:"sources"`
		} `json:"receipt"`
	}
	getContextReceipt(t, taskID, testUserID).Want(http.StatusOK).JSON(&got)
	if len(got.Receipt.Sources) != 2 {
		t.Fatalf("sources = %+v", got.Receipt.Sources)
	}
	row := got.Receipt.Sources[1]
	if row["skill_id"] != skill.ID || row["revision_id"] != v1.ID || row["skill_version"] != float64(1) || row["content"] != nil {
		t.Fatalf("skill source = %+v, want v1 metadata only", row)
	}
}

func TestTaskContextReceipt_DropsUnmatchedSkillVersions(t *testing.T) {
	_, taskID := contextReceiptFixture(t, "stale-version")
	skill := createVersionTestSkill(t, "receipt-unmatched", nil)
	v := listVersions(t, skill.ID)[0]
	other := dbfx.Workspace(t, "Other receipt workspace", "other-receipt-workspace")
	foreign := dbfx.Insert(t, "skill_version", testutil.Cols{
		"workspace_id": other, "skill_id": skill.ID, "version": 2,
		"name": "foreign", "content_hash": "fixture", "source": "create",
	})
	for _, tc := range []struct {
		label, skillID, revisionID string
		version                    int32
	}{
		{"wrong number", skill.ID, v.ID, v.Version + 1},
		{"wrong skill", taskID, v.ID, v.Version},
		{"missing version", skill.ID, taskID, v.Version},
		{"other workspace", skill.ID, foreign, 2},
	} {
		t.Run(tc.label, func(t *testing.T) {
			receipt := sampleContextReceipt()
			source := receipt["sources"].([]map[string]any)[1]
			source["skill_id"], source["revision_id"], source["skill_version"] = tc.skillID, tc.revisionID, tc.version
			reportContextReceipt(t, taskID, receipt).Want(http.StatusNoContent)
			var got contextReceiptResponse
			getContextReceipt(t, taskID, testUserID).Want(http.StatusOK).JSON(&got)
			row := got.Receipt.Sources[1]
			if row.SkillID != "" || row.RevisionID != "" || row.SkillVersion != 0 || row.SHA256 != source["sha256"] {
				t.Fatalf("unmatched revision must leave just the original evidence: %+v", row)
			}
		})
	}
}

func TestTaskContextReceipt_IgnoresOtherSourceRevisions(t *testing.T) {
	_, taskID := contextReceiptFixture(t, "future-source")
	receipt := sampleContextReceipt()
	source := receipt["sources"].([]map[string]any)[0]
	source["kind"], source["revision_id"] = "agent_instructions", "97d84b3d-931c-404d-87da-56a982922baa"
	reportContextReceipt(t, taskID, receipt).Want(http.StatusNoContent)
	var got contextReceiptResponse
	getContextReceipt(t, taskID, testUserID).Want(http.StatusOK).JSON(&got)
	if s := got.Receipt.Sources[0]; s.RevisionID != "" || s.SHA256 != source["sha256"] {
		t.Fatalf("unsupported source revision changed the existing receipt: %+v", s)
	}
}

func TestTaskContextReceipt_DoesNotGrantSkillHistoryAccess(t *testing.T) {
	reader := skillAccessMember(t, "receipt-reader")
	skill := createRestrictedSkillAs(t, testUserID)
	dbfx.Cleanup(t, "DELETE FROM skill_version WHERE skill_id = $1", skill.ID)
	v := listVersions(t, skill.ID)[0]
	_, taskID := contextReceiptFixture(t, "restricted-history")
	receipt := sampleContextReceipt()
	source := receipt["sources"].([]map[string]any)[1]
	source["name"], source["skill_id"], source["revision_id"], source["skill_version"] = skill.Name, skill.ID, v.ID, v.Version
	reportContextReceipt(t, taskID, receipt).Want(http.StatusNoContent)
	var got contextReceiptResponse
	getContextReceipt(t, taskID, reader).Want(http.StatusOK).JSON(&got)
	row := got.Receipt.Sources[1]
	if row.SkillID != skill.ID || row.RevisionID != v.ID || row.SkillVersion != 1 {
		t.Fatalf("missing link in the run: %+v", row)
	}
	req := asUser(skillVersionRequest(http.MethodGet, row.SkillID, "1", ""), reader)
	wantSkillAccessDenied(t, testutil.Call(t, testHandler.GetSkillVersion, req))
}
