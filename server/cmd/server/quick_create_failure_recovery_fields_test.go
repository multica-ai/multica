package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
		testPool.Exec(context.Background(), testutil.DeleteTaskByID, task.ID)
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
