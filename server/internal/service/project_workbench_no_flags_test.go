package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestProjectWorkbench_WorksWithoutFlagsAndKeepsOrdinaryChat verifies that the
// background side of the Projects workbench runs with no feature flag set:
//   - A manual project check-in starts.
//   - Project chat wakeups fire, WakeNow, pass CheckClaim, and receive project callback
//     duplicate-reminder guidance; ordinary chat wakeups stay on classic prompt without
//     1.0 SilentOnSelfHandled instructions.
//   - Project chat activity publishes `chat:project_activity` events for replies.
//   - A `chat_turn` autopilot resolves the project main chat as its target.
func TestProjectWorkbench_WorksWithoutFlagsAndKeepsOrdinaryChat(t *testing.T) {
	ctx := context.Background()
	pool := sharedTestPool(t)
	q := db.New(pool)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())

	owner := fx.User(t, "NP Owner", "np-owner-"+suffix+"@example.test")
	ws := fx.Workspace(t, "NP WS", "np-ws-"+suffix, testutil.Cols{"issue_prefix": "NP"})
	fx.UserID, fx.WorkspaceID = owner, ws
	fx.Member(t, ws, owner, "owner")
	rt := fx.Runtime(t, "NP RT", testutil.Cols{"owner_id": owner, "status": "online"})
	agent := fx.Agent(t, "NP Lead", rt, testutil.Cols{"owner_id": owner})

	projectID := fx.Project(t, "Standalone Project", testutil.Cols{
		"description": "Overview v1",
		"visibility":  projectaccess.VisibilityWorkspace,
	})
	projSessionID := fx.ChatSession(t, agent, testutil.Cols{
		"creator_id":      owner,
		"project_id":      projectID,
		"is_project_main": true,
	})
	ordinarySessionID := fx.ChatSession(t, agent, testutil.Cols{
		"creator_id":      owner,
		"is_project_main": false,
	})
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM chat_wakeup WHERE chat_session_id IN ($1, $2)`, projSessionID, ordinarySessionID)
		pool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id IN ($1, $2)`, projSessionID, ordinarySessionID)
		pool.Exec(ctx, testutil.DeleteTasksWhere(`chat_session_id IN ($1, $2)`), projSessionID, ordinarySessionID)
	})

	baseTime := time.Now().UTC().Add(-2 * time.Hour)
	fx.Exec(t, `
		UPDATE project
		SET lead_agent_id = $2,
		    chat_session_id = $3,
		    checkin_enabled = true,
		    checkin_interval_seconds = 3600,
		    checkin_next_at = now() - interval '5 minutes',
		    checkin_last_checked_at = $4,
		    overview_updated_at = now(),
		    checkin_last_overview_hash = 'old-hash',
		    checkin_last_resources_hash = ''
		WHERE id = $1`, projectID, agent, projSessionID, baseTime)

	bus := events.New()
	var activityEvents []events.Event
	bus.Subscribe(protocol.EventProjectChatActivity, func(e events.Event) {
		activityEvents = append(activityEvents, e)
	})

	taskSvc := &TaskService{Queries: q, TxStarter: pool, Bus: bus}
	wkSvc := &ChatWakeupService{Tasks: taskSvc}
	checkinSvc := &ProjectCheckinService{Tasks: taskSvc}

	// 1. Project check-in runs.
	if _, err := checkinSvc.ProjectCheckin(ctx, util.MustParseUUID(ws), util.MustParseUUID(projectID), util.MustParseUUID(owner), "en", true); err != nil {
		t.Fatalf("ProjectCheckin: %v", err)
	}

	// 2. Wakeup prompt split: project main chat gets project callback rule,
	// ordinary chat stays on classic prompt (no --silent / Self-handled signals).
	issueID := fx.Issue(t, "Tracked task", testutil.Cols{"project_id": projectID})
	condBytes, _ := json.Marshal(ChatWakeupCondition{Type: "issue", IssueID: issueID})
	projWakeup := db.ChatWakeup{
		ID:            util.MustParseUUID(uuid.NewString()),
		WorkspaceID:   util.MustParseUUID(ws),
		ChatSessionID: util.MustParseUUID(projSessionID),
		AgentID:       util.MustParseUUID(agent),
		RequesterID:   util.MustParseUUID(owner),
		Kind:          "condition",
		Status:        "active",
		Condition:     condBytes,
		Instruction:   "Follow up on tracked task",
	}
	projPrompt := wkSvc.turnInput(ctx, projWakeup, ChatWakeupReasonCondition, nil, false)
	if !strings.Contains(projPrompt, "Project callbacks:") {
		t.Fatalf("expected project wakeup prompt to include Project callbacks rule, got:\n%s", projPrompt)
	}

	ordinaryWakeup := projWakeup
	ordinaryWakeup.ID = util.MustParseUUID(uuid.NewString())
	ordinaryWakeup.ChatSessionID = util.MustParseUUID(ordinarySessionID)
	ordinaryPrompt := wkSvc.turnInput(ctx, ordinaryWakeup, ChatWakeupReasonCondition, nil, false)
	if strings.Contains(ordinaryPrompt, "--silent") || strings.Contains(ordinaryPrompt, "Project callbacks:") {
		t.Fatalf("expected ordinary chat wakeup prompt without project or 1.0 rules, got:\n%s", ordinaryPrompt)
	}

	// 3. Project wakeup WakeNow succeeds and its task can be claimed.
	dueAt := time.Now().UTC().Add(time.Hour)
	wkID := fx.Insert(t, "chat_wakeup", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    ws,
		"chat_session_id": projSessionID,
		"agent_id":        agent,
		"requester_id":    owner,
		"title":           "Project follow-up",
		"instruction":     "Check milestone",
		"kind":            "at",
		"fire_at":         dueAt,
		"next_eval_at":    dueAt,
		"expires_at":      dueAt,
	})
	// Clear the running check-in task so WakeNow can enqueue cleanly.
	fx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE chat_session_id = $1 AND status IN ('queued', 'running')`, projSessionID)
	fired, err := wkSvc.WakeNow(ctx, util.MustParseUUID(projSessionID), util.MustParseUUID(wkID), util.MustParseUUID(owner))
	if err != nil {
		t.Fatalf("WakeNow(project wakeup): %v", err)
	}
	if !fired.LastTaskID.Valid {
		t.Fatal("expected WakeNow to enqueue a task")
	}
	wkTask, err := q.GetAgentTask(ctx, fired.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wkSvc.CheckClaim(ctx, wkTask); err != nil {
		t.Fatalf("CheckClaim(project wakeup): %v", err)
	}

	// 4. publishProjectChatActivity emits chat:project_activity.
	replyMsgID := fx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": projSessionID,
		"role":            "assistant",
		"content":         "Lead reply",
		"message_kind":    protocol.ChatMessageKindMessage,
	})
	cs, err := q.GetChatSession(ctx, util.MustParseUUID(projSessionID))
	if err != nil {
		t.Fatal(err)
	}
	taskSvc.publishProjectChatActivity(ctx, cs, util.MustParseUUID(replyMsgID))
	if len(activityEvents) != 1 {
		t.Fatalf("expected 1 chat:project_activity event, got %d", len(activityEvents))
	}

	// 5. Autopilot chat_turn resolves the project chat as its target.
	apSvc := &AutopilotService{Queries: q, TxStarter: pool, TaskSvc: taskSvc}
	ap := db.Autopilot{
		ID:                  util.MustParseUUID(uuid.NewString()),
		WorkspaceID:         util.MustParseUUID(ws),
		ProjectID:           util.MustParseUUID(projectID),
		TargetChatSessionID: util.MustParseUUID(projSessionID),
		ExecutionMode:       "chat_turn",
		CreatedByType:       "member",
		CreatedByID:         util.MustParseUUID(owner),
	}
	target, skipped, err := apSvc.resolveChatTurnTarget(ctx, ap, util.MustParseUUID(owner), pgtype.UUID{})
	if err != nil || skipped != nil {
		t.Fatalf("resolveChatTurnTarget: err=%v skipped=%+v", err, skipped)
	}
	if target.session.ID != util.MustParseUUID(projSessionID) {
		t.Fatalf("unexpected resolved session: %v", target.session.ID)
	}
}
