package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestQuickCreateFailure_InboxKeepsOriginalRequestFields is the regression for
// #12639: the failed quick-create notification only carried the prompt and
// agent, so "Submit again" and "Open full form" recreated the issue without
// its project, parent issue, squad, priority, due date and attachments.
func TestQuickCreateFailure_InboxKeepsOriginalRequestFields(t *testing.T) {
	ctx := context.Background()
	queries := db.New(testPool)
	taskSvc := service.NewTaskService(queries, testPool, nil, events.New())

	var agentID string
	if err := testPool.QueryRow(ctx,
		`SELECT id::text FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1`,
		testWorkspaceID,
	).Scan(&agentID); err != nil {
		t.Fatalf("load fixture agent: %v", err)
	}

	newUUID := func() pgtype.UUID {
		var id pgtype.UUID
		if err := testPool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&id); err != nil {
			t.Fatalf("generate uuid: %v", err)
		}
		return id
	}
	projectID, parentID, squadID, attachmentID := newUUID(), newUUID(), newUUID(), newUUID()

	task, err := taskSvc.EnqueueQuickCreateTask(ctx,
		parseUUID(testWorkspaceID),
		parseUUID(testUserID),
		parseUUID(agentID),
		squadID,
		"add the export button to the reports page",
		"high",
		"2026-12-31",
		projectID,
		parentID,
		[]pgtype.UUID{attachmentID},
	)
	if err != nil {
		t.Fatalf("EnqueueQuickCreateTask: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, task.ID)
		deleteInboxForTask(task.ID)
	})

	if _, err := testPool.Exec(ctx,
		`UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = now() WHERE id = $1`,
		task.ID,
	); err != nil {
		t.Fatalf("dispatch task: %v", err)
	}
	if _, err := queries.StartAgentTaskWithSupplement(ctx, db.StartAgentTaskWithSupplementParams{TaskID: task.ID}); err != nil {
		t.Fatalf("StartAgentTaskWithSupplement: %v", err)
	}
	result, _ := json.Marshal(map[string]any{"output": "Error: could not create the issue"})
	if _, err := taskSvc.CompleteTask(ctx, task.ID, result, "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
	requireQuickCreateOutcomeInbox(t, task.ID, "quick_create_failed")

	var raw []byte
	if err := testPool.QueryRow(ctx, `
		SELECT details FROM inbox_item
		WHERE recipient_type = 'member' AND recipient_id = $1
		  AND type = 'quick_create_failed' AND details->>'task_id' = $2::text
		ORDER BY created_at DESC LIMIT 1
	`, testUserID, task.ID).Scan(&raw); err != nil {
		t.Fatalf("load failure details: %v", err)
	}
	var details map[string]any
	if err := json.Unmarshal(raw, &details); err != nil {
		t.Fatalf("decode failure details: %v", err)
	}

	want := map[string]string{
		"original_prompt": "add the export button to the reports page",
		"project_id":      util.UUIDToString(projectID),
		"parent_issue_id": util.UUIDToString(parentID),
		"squad_id":        util.UUIDToString(squadID),
		"priority":        "high",
		"due_date":        "2026-12-31",
	}
	for key, value := range want {
		if got, _ := details[key].(string); got != value {
			t.Errorf("details[%q] = %q, want %q", key, got, value)
		}
	}
	ids, _ := details["attachment_ids"].([]any)
	if len(ids) != 1 || ids[0] != util.UUIDToString(attachmentID) {
		t.Errorf("details[attachment_ids] = %v, want [%s]", details["attachment_ids"], util.UUIDToString(attachmentID))
	}
}

func TestQuickCreateCancel_InboxKeepsOriginalRequestFields(t *testing.T) {
	ctx := context.Background()
	queries := db.New(testPool)
	bus := events.New()
	taskSvc := service.NewTaskService(queries, testPool, nil, bus)

	var agentID string
	if err := testPool.QueryRow(ctx,
		`SELECT id::text FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1`,
		testWorkspaceID,
	).Scan(&agentID); err != nil {
		t.Fatalf("load fixture agent: %v", err)
	}

	newUUID := func() pgtype.UUID {
		var id pgtype.UUID
		if err := testPool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&id); err != nil {
			t.Fatalf("generate uuid: %v", err)
		}
		return id
	}
	projectID, parentID, squadID, attachmentID := newUUID(), newUUID(), newUUID(), newUUID()

	task, err := taskSvc.EnqueueQuickCreateTask(ctx,
		parseUUID(testWorkspaceID),
		parseUUID(testUserID),
		parseUUID(agentID),
		squadID,
		"add keyboard shortcut for inbox archive",
		"high",
		"2026-12-31",
		projectID,
		parentID,
		[]pgtype.UUID{attachmentID},
	)
	if err != nil {
		t.Fatalf("EnqueueQuickCreateTask: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, task.ID)
		deleteInboxForTask(task.ID)
	})

	eventCount := 0
	var eventSeverity string
	taskIDStr := util.UUIDToString(task.ID)
	bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		item, ok := e.Payload.(map[string]any)["item"].(map[string]any)
		if !ok {
			return
		}
		var details map[string]any
		switch raw := item["details"].(type) {
		case json.RawMessage:
			if err := json.Unmarshal(raw, &details); err != nil {
				return
			}
		case map[string]any:
			details = raw
		default:
			return
		}
		if details["task_id"] == taskIDStr {
			eventCount++
			eventSeverity, _ = item["severity"].(string)
		}
	})

	actor := service.TaskCancellationActor{Type: "member", ID: parseUUID(testUserID), Name: "Alice"}
	if _, err := taskSvc.CancelTaskByUser(ctx, task.ID, actor); err != nil {
		t.Fatalf("CancelTaskByUser: %v", err)
	}

	var severity, body string
	var raw []byte
	if err := testPool.QueryRow(ctx, `
		SELECT severity, COALESCE(body, ''), details FROM inbox_item
		WHERE recipient_type = 'member' AND recipient_id = $1
		  AND type = 'quick_create_cancelled' AND details->>'task_id' = $2::text
		ORDER BY created_at DESC LIMIT 1
	`, testUserID, task.ID).Scan(&severity, &body, &raw); err != nil {
		t.Fatalf("load cancelled details: %v", err)
	}
	if severity != "info" || eventSeverity != "info" {
		t.Fatalf("severity = %q (event %q), want info", severity, eventSeverity)
	}
	if body == "" {
		t.Fatal("expected non-empty fallback body for older clients")
	}

	var details map[string]any
	if err := json.Unmarshal(raw, &details); err != nil {
		t.Fatalf("decode cancelled details: %v", err)
	}
	if _, hasErr := details["error"]; hasErr {
		t.Fatalf("user-initiated cancel must not populate details.error, got %v", details["error"])
	}
	want := map[string]string{
		"original_prompt": "add keyboard shortcut for inbox archive",
		"project_id":      util.UUIDToString(projectID),
		"parent_issue_id": util.UUIDToString(parentID),
		"squad_id":        util.UUIDToString(squadID),
		"priority":        "high",
		"due_date":        "2026-12-31",
		"cancelled_by":    "Alice",
	}
	for key, value := range want {
		if got, _ := details[key].(string); got != value {
			t.Errorf("details[%q] = %q, want %q", key, got, value)
		}
	}
	ids, _ := details["attachment_ids"].([]any)
	if len(ids) != 1 || ids[0] != util.UUIDToString(attachmentID) {
		t.Errorf("details[attachment_ids] = %v, want [%s]", details["attachment_ids"], util.UUIDToString(attachmentID))
	}

	// Idempotency: cancelling an already-cancelled task must not emit a duplicate inbox item.
	if _, err := taskSvc.CancelTaskByUser(ctx, task.ID, actor); err != nil {
		t.Fatalf("second CancelTaskByUser: %v", err)
	}
	var count int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM inbox_item WHERE details->>'task_id' = $1::text
	`, task.ID).Scan(&count); err != nil {
		t.Fatalf("count inbox items: %v", err)
	}
	if count != 1 || eventCount != 1 {
		t.Fatalf("inbox rows=%d events=%d after duplicate cancel, want 1/1", count, eventCount)
	}
}

func TestQuickCreateCancel_ReconcilesCompletedWhenIssueAlreadyCreated(t *testing.T) {
	ctx := context.Background()
	queries := db.New(testPool)
	taskSvc := service.NewTaskService(queries, testPool, nil, events.New())
	fx := workspaceFixture(t)

	var agentID string
	if err := testPool.QueryRow(ctx,
		`SELECT id::text FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1`,
		testWorkspaceID,
	).Scan(&agentID); err != nil {
		t.Fatalf("load fixture agent: %v", err)
	}

	task, err := taskSvc.EnqueueQuickCreateTask(ctx,
		parseUUID(testWorkspaceID),
		parseUUID(testUserID),
		parseUUID(agentID),
		pgtype.UUID{},
		"already created before cancel",
		"",
		"",
		pgtype.UUID{},
		pgtype.UUID{},
		nil,
	)
	if err != nil {
		t.Fatalf("EnqueueQuickCreateTask: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, task.ID)
		deleteInboxForTask(task.ID)
	})

	issueID := fx.Issue(t, "Created before cancel", testutil.Cols{
		"creator_type": "agent",
		"creator_id":   agentID,
		"origin_type":  "quick_create",
		"origin_id":    util.UUIDToString(task.ID),
	})

	actor := service.TaskCancellationActor{Type: "member", ID: parseUUID(testUserID), Name: "Alice"}
	if _, err := taskSvc.CancelTaskByUser(ctx, task.ID, actor); err != nil {
		t.Fatalf("CancelTaskByUser: %v", err)
	}

	requireQuickCreateOutcomeInbox(t, task.ID, "quick_create_done")
	var cancelledCount int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM inbox_item
		WHERE type = 'quick_create_cancelled' AND details->>'task_id' = $1::text
	`, task.ID).Scan(&cancelledCount); err != nil {
		t.Fatalf("count cancelled inbox: %v", err)
	}
	if cancelledCount != 0 {
		t.Fatalf("expected 0 quick_create_cancelled rows when issue already exists, got %d", cancelledCount)
	}
	var linkedIssue string
	if err := testPool.QueryRow(ctx, `SELECT COALESCE(issue_id::text, '') FROM agent_task_queue WHERE id = $1`, task.ID).Scan(&linkedIssue); err != nil {
		t.Fatalf("read task issue_id: %v", err)
	}
	if linkedIssue != issueID {
		t.Fatalf("task.issue_id = %q, want %q", linkedIssue, issueID)
	}
}

func TestQuickCreateCancel_WithReasonPersistsErrorInDetails(t *testing.T) {
	ctx := context.Background()
	queries := db.New(testPool)
	taskSvc := service.NewTaskService(queries, testPool, nil, events.New())

	var agentID string
	if err := testPool.QueryRow(ctx,
		`SELECT id::text FROM agent WHERE workspace_id = $1 ORDER BY created_at ASC LIMIT 1`,
		testWorkspaceID,
	).Scan(&agentID); err != nil {
		t.Fatalf("load fixture agent: %v", err)
	}

	task, err := taskSvc.EnqueueQuickCreateTask(ctx,
		parseUUID(testWorkspaceID),
		parseUUID(testUserID),
		parseUUID(agentID),
		pgtype.UUID{},
		"server cancel prompt",
		"",
		"",
		pgtype.UUID{},
		pgtype.UUID{},
		nil,
	)
	if err != nil {
		t.Fatalf("EnqueueQuickCreateTask: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, task.ID)
		deleteInboxForTask(task.ID)
	})

	if _, err := taskSvc.CancelTaskWithReason(
		ctx,
		task.ID,
		"runtime access was revoked (Bearer sk-ant-secret1234567890abcdef)",
		"runtime_revoked",
	); err != nil {
		t.Fatalf("CancelTaskWithReason: %v", err)
	}

	body, errDetail, _ := requireQuickCreateOutcomeInbox(t, task.ID, "quick_create_cancelled")
	if !strings.Contains(errDetail, "runtime access was revoked") || strings.Contains(errDetail, "sk-ant-secret1234567890abcdef") {
		t.Fatalf("expected redacted server error in details.error, got %q", errDetail)
	}
	if body != errDetail {
		t.Fatalf("expected body %q to match redacted error %q", body, errDetail)
	}
	var severity string
	if err := testPool.QueryRow(ctx, `
		SELECT severity FROM inbox_item WHERE type = 'quick_create_cancelled' AND details->>'task_id' = $1::text
	`, task.ID).Scan(&severity); err != nil {
		t.Fatalf("read severity: %v", err)
	}
	if severity != "action_required" {
		t.Fatalf("severity = %q, want action_required", severity)
	}
}

func TestQuickCreateCancel_BulkAgentCancelWritesRecoveryInbox(t *testing.T) {
	ctx := context.Background()
	queries := db.New(testPool)
	taskSvc := service.NewTaskService(queries, testPool, nil, events.New())
	fx := workspaceFixture(t)
	runtimeID := fx.Runtime(t, "Bulk cancel quick-create runtime")
	agentID := fx.Agent(t, "Bulk cancel quick-create agent", runtimeID)

	task, err := taskSvc.EnqueueQuickCreateTask(ctx,
		parseUUID(testWorkspaceID),
		parseUUID(testUserID),
		parseUUID(agentID),
		pgtype.UUID{},
		"bulk cancel quick-create",
		"",
		"",
		pgtype.UUID{},
		pgtype.UUID{},
		nil,
	)
	if err != nil {
		t.Fatalf("EnqueueQuickCreateTask: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, task.ID)
		deleteInboxForTask(task.ID)
	})

	cancelled, err := taskSvc.CancelTasksForAgent(ctx, parseUUID(agentID))
	if err != nil {
		t.Fatalf("CancelTasksForAgent: %v", err)
	}
	if len(cancelled) != 1 || cancelled[0].ID != task.ID {
		t.Fatalf("cancelled = %+v, want [%s]", cancelled, util.UUIDToString(task.ID))
	}
	requireQuickCreateOutcomeInbox(t, task.ID, "quick_create_cancelled")
}
