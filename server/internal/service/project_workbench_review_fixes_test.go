package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func projectWorkbenchFlags(workspaceIDs ...string) *featureflag.Service {
	p := featureflag.NewStaticProvider()
	if len(workspaceIDs) > 0 {
		p.Set(featureflags.ProjectWorkbenchV0, featureflag.Rule{
			Default: false,
			AllowBy: "workspace_id",
			Allow:   workspaceIDs,
		})
	}
	return featureflag.NewService(p)
}

// TestProjectCheckin_TracksResourcesOverviewOfflineAndOrdinaryChat verifies
// Must-fix #1 (plus flag & private-scope checks from #3/#4):
//   - No-change tick skips with skipped_no_change (no SQL error on project_resource)
//   - Overview edits trigger a project_checkin message even if an ordinary chat
//     message was posted afterwards (ordinary chat never swallows pending changes)
//   - Resource create, update, and delete each trigger check-in
//   - Offline skip preserves checkin_last_checked_at & hashes so returning online
//     still catches the earlier change
//   - Workspace flag disabled skips check-in
//   - Private project where Lead owner lacks membership skips before reading data
func TestProjectCheckin_TracksResourcesOverviewOfflineAndOrdinaryChat(t *testing.T) {
	ctx := context.Background()
	pool := sharedTestPool(t)
	q := db.New(pool)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())

	owner := fx.User(t, "Checkin Owner", "checkin-owner-"+suffix+"@example.test")
	ws := fx.Workspace(t, "Checkin WS", "checkin-ws-"+suffix, testutil.Cols{"issue_prefix": "CK"})
	fx.UserID, fx.WorkspaceID = owner, ws
	fx.Member(t, ws, owner, "owner")
	rt := fx.Runtime(t, "Checkin Runtime", testutil.Cols{"owner_id": owner, "status": "online"})
	agent := fx.Agent(t, "Checkin Lead", rt, testutil.Cols{"owner_id": owner})

	projectID := fx.Project(t, "Workbench Alpha", testutil.Cols{
		"description": "Initial overview",
		"visibility":  projectaccess.VisibilityWorkspace,
	})
	sessionID := fx.ChatSession(t, agent, testutil.Cols{
		"creator_id":      owner,
		"project_id":      projectID,
		"is_project_main": true,
	})
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id = $1`, sessionID)
		pool.Exec(ctx, `DELETE FROM agent_task_queue WHERE chat_session_id = $1`, sessionID)
		pool.Exec(ctx, `DELETE FROM project_resource WHERE project_id = $1`, projectID)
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
		    overview_updated_at = $4,
		    resources_updated_at = $4,
		    checkin_last_overview_hash = md5(coalesce(description, '')),
		    checkin_last_resources_hash = ''
		WHERE id = $1`, projectID, agent, sessionID, baseTime)

	flags := projectWorkbenchFlags(ws)
	taskSvc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), FeatureFlags: flags}
	svc := &ProjectCheckinService{Tasks: taskSvc, FeatureFlags: flags}

	resetDue := func() {
		t.Helper()
		fx.Exec(t, `UPDATE project SET checkin_next_at = now() - interval '1 minute' WHERE id = $1`, projectID)
	}
	clearPendingTasks := func() {
		t.Helper()
		fx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE chat_session_id = $1 AND status IN ('queued','dispatched','running')`, sessionID)
	}
	latestCheckinMsg := func() db.ChatMessage {
		t.Helper()
		var id pgtype.UUID
		if err := pool.QueryRow(ctx, `
			SELECT id FROM chat_message
			WHERE chat_session_id = $1 AND message_kind = $2
			ORDER BY created_at DESC LIMIT 1`, sessionID, protocol.ChatMessageKindProjectCheckin).Scan(&id); err != nil {
			t.Fatalf("query latest project_checkin message: %v", err)
		}
		m, err := q.GetChatMessage(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	loadProject := func() db.Project {
		t.Helper()
		proj, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
			ID:          util.MustParseUUID(projectID),
			WorkspaceID: util.MustParseUUID(ws),
		})
		if err != nil {
			t.Fatal(err)
		}
		return proj
	}

	// 1. No-change tick -> skipped_no_change, zero check-in tasks.
	if err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick (no change): %v", err)
	}
	p := loadProject()
	if p.CheckinLastOutcome.String != "skipped_no_change" {
		t.Fatalf("no-change outcome = %q, want skipped_no_change", p.CheckinLastOutcome.String)
	}
	if n := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1`, sessionID); n != 0 {
		t.Fatalf("no-change enqueued %d tasks, want 0", n)
	}

	// 2. Overview edit followed by an ordinary chat message must NOT swallow the edit.
	if _, err := q.UpdateProjectDescription(ctx, db.UpdateProjectDescriptionParams{
		ID:          util.MustParseUUID(projectID),
		WorkspaceID: util.MustParseUUID(ws),
		Description: pgtype.Text{String: "Updated overview with milestone 2", Valid: true},
	}); err != nil {
		t.Fatalf("UpdateProjectDescription: %v", err)
	}
	fx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID,
		"role":            "user",
		"content":         "Just checking in manually",
		"message_kind":    protocol.ChatMessageKindMessage,
		"created_at":      time.Now().UTC().Add(5 * time.Second),
	})
	resetDue()
	if err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick (overview updated): %v", err)
	}
	p = loadProject()
	if p.CheckinLastOutcome.String != "triggered" {
		t.Fatalf("overview edit outcome = %q, want triggered", p.CheckinLastOutcome.String)
	}
	msg := latestCheckinMsg()
	if msg.MessageKind != protocol.ChatMessageKindProjectCheckin {
		t.Fatalf("message_kind = %q, want %q", msg.MessageKind, protocol.ChatMessageKindProjectCheckin)
	}
	if !strings.Contains(msg.Content, "Project Overview was updated") {
		t.Fatalf("overview check-in prompt missing overview summary:\n%s", msg.Content)
	}

	// 3. Resource create -> update -> delete each trigger check-in.
	clearPendingTasks()
	resID := fx.Insert(t, "project_resource", testutil.Cols{
		"project_id":    projectID,
		"workspace_id":  ws,
		"resource_type": "github_repo",
		"resource_ref":  `{"url":"https://github.com/example/alpha"}`,
		"label":         "Alpha Repo",
		"position":      0,
	})
	if err := q.TouchProjectResourcesUpdatedAt(ctx, db.TouchProjectResourcesUpdatedAtParams{
		ID:          util.MustParseUUID(projectID),
		WorkspaceID: util.MustParseUUID(ws),
	}); err != nil {
		t.Fatal(err)
	}
	resetDue()
	if err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick (resource created): %v", err)
	}
	p = loadProject()
	if p.CheckinLastOutcome.String != "triggered" {
		t.Fatalf("resource create outcome = %q, want triggered", p.CheckinLastOutcome.String)
	}

	// Resource update (label edit).
	clearPendingTasks()
	fx.Exec(t, `UPDATE project_resource SET label = 'Alpha Repo Renamed' WHERE id = $1`, resID)
	if err := q.TouchProjectResourcesUpdatedAt(ctx, db.TouchProjectResourcesUpdatedAtParams{
		ID:          util.MustParseUUID(projectID),
		WorkspaceID: util.MustParseUUID(ws),
	}); err != nil {
		t.Fatal(err)
	}
	resetDue()
	if err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick (resource updated): %v", err)
	}
	p = loadProject()
	if p.CheckinLastOutcome.String != "triggered" {
		t.Fatalf("resource update outcome = %q, want triggered", p.CheckinLastOutcome.String)
	}

	// Resource delete (row removed completely).
	clearPendingTasks()
	fx.Exec(t, `DELETE FROM project_resource WHERE id = $1`, resID)
	if err := q.TouchProjectResourcesUpdatedAt(ctx, db.TouchProjectResourcesUpdatedAtParams{
		ID:          util.MustParseUUID(projectID),
		WorkspaceID: util.MustParseUUID(ws),
	}); err != nil {
		t.Fatal(err)
	}
	resetDue()
	if err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick (resource deleted): %v", err)
	}
	p = loadProject()
	if p.CheckinLastOutcome.String != "triggered" {
		t.Fatalf("resource delete outcome = %q, want triggered", p.CheckinLastOutcome.String)
	}

	// 4. Offline skip must NOT advance checkin_last_checked_at or overwrite hashes.
	clearPendingTasks()
	beforeOfflineCheckedAt := p.CheckinLastCheckedAt.Time
	beforeOfflineOverviewHash := p.CheckinLastOverviewHash.String
	if _, err := q.UpdateProjectDescription(ctx, db.UpdateProjectDescriptionParams{
		ID:          util.MustParseUUID(projectID),
		WorkspaceID: util.MustParseUUID(ws),
		Description: pgtype.Text{String: "Edited while Lead runtime is offline", Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE agent_runtime SET status = 'offline' WHERE id = $1`, rt)
	resetDue()
	if err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick (offline): %v", err)
	}
	p = loadProject()
	if p.CheckinLastOutcome.String != "skipped_offline" {
		t.Fatalf("offline outcome = %q, want skipped_offline", p.CheckinLastOutcome.String)
	}
	if !p.CheckinLastCheckedAt.Time.Equal(beforeOfflineCheckedAt) {
		t.Fatalf("offline skip mutated checkin_last_checked_at: got %v, want %v", p.CheckinLastCheckedAt.Time, beforeOfflineCheckedAt)
	}
	if p.CheckinLastOverviewHash.String != beforeOfflineOverviewHash {
		t.Fatalf("offline skip mutated checkin_last_overview_hash: got %q, want %q", p.CheckinLastOverviewHash.String, beforeOfflineOverviewHash)
	}

	// Bring runtime back online -> earlier Overview edit MUST trigger check-in now.
	fx.Exec(t, `UPDATE agent_runtime SET status = 'online' WHERE id = $1`, rt)
	resetDue()
	if err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick (back online): %v", err)
	}
	p = loadProject()
	if p.CheckinLastOutcome.String != "triggered" {
		t.Fatalf("post-offline outcome = %q, want triggered", p.CheckinLastOutcome.String)
	}

	// 5. Workspace rollout flag disabled -> Tick skips without enqueuing.
	clearPendingTasks()
	if _, err := q.UpdateProjectDescription(ctx, db.UpdateProjectDescriptionParams{
		ID:          util.MustParseUUID(projectID),
		WorkspaceID: util.MustParseUUID(ws),
		Description: pgtype.Text{String: "Edited while flag off", Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	tasksBefore := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1`, sessionID)
	disabledFlags := projectWorkbenchFlags() // disabled for all workspaces
	disabledSvc := &ProjectCheckinService{
		Tasks:        &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), FeatureFlags: disabledFlags},
		FeatureFlags: disabledFlags,
	}
	resetDue()
	if err := disabledSvc.Tick(ctx); err != nil {
		t.Fatalf("Tick (flag off): %v", err)
	}
	tasksAfter := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1`, sessionID)
	if tasksAfter != tasksBefore {
		t.Fatalf("flag-off check-in enqueued %d new tasks, want 0", tasksAfter-tasksBefore)
	}

	// 6. Private project where Lead Agent's owner is NOT a member -> skipped_permission_denied.
	clearPendingTasks()
	otherOwner := fx.User(t, "Outsider Owner", "outsider-"+suffix+"@example.test")
	fx.Member(t, ws, otherOwner, "member")
	rt2 := fx.Runtime(t, "Outsider Runtime", testutil.Cols{"owner_id": otherOwner, "status": "online"})
	outsiderAgent := fx.Agent(t, "Outsider Lead", rt2, testutil.Cols{
		"owner_id":        otherOwner,
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	fx.Insert(t, "agent_invocation_target", testutil.Cols{
		"agent_id":    outsiderAgent,
		"target_type": "workspace",
		"target_id":   ws,
	})
	fx.Exec(t, `UPDATE project SET visibility = $2, lead_agent_id = $3 WHERE id = $1`, projectID, projectaccess.VisibilityPrivate, outsiderAgent)
	fx.Exec(t, `UPDATE chat_session SET agent_id = $2 WHERE id = $1`, sessionID, outsiderAgent)
	fx.InsertNoID(t, "project_member", testutil.Cols{
		"workspace_id": ws,
		"project_id":   projectID,
		"user_id":      owner,
	}, "project_id = $1 AND user_id = $2", projectID, owner)
	resetDue()
	if err := svc.Tick(ctx); err != nil {
		t.Fatalf("Tick (private access denied): %v", err)
	}
	p = loadProject()
	if p.CheckinLastOutcome.String != "paused_permission" || p.CheckinEnabled {
		t.Fatalf("private-project denied = outcome:%q enabled:%v, want paused_permission / false", p.CheckinLastOutcome.String, p.CheckinEnabled)
	}
	if n := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1`, sessionID); n != tasksAfter {
		t.Fatalf("private-project denied check-in still enqueued a task")
	}
}

// TestLeadSwap_IsolatesLateCompletionAndReauthorizesWakeups verifies Must-fix #2:
//   - Agent A running -> swap Lead to Agent B -> A completing/failing/cancelling late
//     does NOT overwrite B's chat_session.session_id/work_dir, and isolates A's state
//     into chat_session_agent_state.
//   - ReauthorizeForAgentSwap migrates authorized wakeups to B and fails unauthorized ones.
//   - Stale queued wakeup task belonging to A is rejected at CheckClaim after swap to B.
func TestLeadSwap_IsolatesLateCompletionAndReauthorizesWakeups(t *testing.T) {
	ctx := context.Background()
	pool := sharedTestPool(t)
	q := db.New(pool)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())

	owner := fx.User(t, "Swap Owner", "swap-owner-"+suffix+"@example.test")
	teammate := fx.User(t, "Swap Teammate", "swap-mate-"+suffix+"@example.test")
	ws := fx.Workspace(t, "Swap WS", "swap-ws-"+suffix, testutil.Cols{"issue_prefix": "SW"})
	fx.UserID, fx.WorkspaceID = owner, ws
	fx.Member(t, ws, owner, "owner")
	fx.Member(t, ws, teammate, "member")

	rtA := fx.Runtime(t, "Swap RT A", testutil.Cols{"owner_id": owner, "status": "online"})
	rtB := fx.Runtime(t, "Swap RT B", testutil.Cols{"owner_id": owner, "status": "online"})
	agentA := fx.Agent(t, "Lead A", rtA, testutil.Cols{"owner_id": owner, "visibility": "workspace", "permission_mode": "public_to"})
	fx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": agentA, "target_type": "workspace", "target_id": ws})
	// Agent B is private to owner: owner can invoke B, teammate cannot.
	agentB := fx.Agent(t, "Lead B", rtB, testutil.Cols{"owner_id": owner, "visibility": "private", "permission_mode": "private"})

	projectID := fx.Project(t, "Swap Project")
	sessionID := fx.ChatSession(t, agentA, testutil.Cols{
		"creator_id":      owner,
		"project_id":      projectID,
		"is_project_main": true,
		"session_id":      "sess-a-initial",
		"work_dir":        "/work/a-initial",
	})
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM chat_session_agent_state WHERE chat_session_id = $1`, sessionID)
		pool.Exec(ctx, `DELETE FROM chat_wakeup WHERE chat_session_id = $1`, sessionID)
		pool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id = $1`, sessionID)
		pool.Exec(ctx, `DELETE FROM agent_task_queue WHERE chat_session_id = $1`, sessionID)
	})

	// Running task for A + failed task for A + queued wakeup task for A.
	taskAComplete := fx.Task(t, agentA, testutil.Cols{"runtime_id": rtA, "chat_session_id": sessionID, "status": "running"})
	taskAFail := fx.Task(t, agentA, testutil.Cols{"runtime_id": rtA, "chat_session_id": sessionID, "status": "running"})
	taskAStaleWakeup := fx.Task(t, agentA, testutil.Cols{"runtime_id": rtA, "chat_session_id": sessionID, "status": "queued"})
	fx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id = id WHERE id IN ($1, $2, $3)`, taskAComplete, taskAFail, taskAStaleWakeup)

	// Two active wakeups under A: one requested by owner (allowed on B), one by teammate (denied on B).
	wOwnerID := fx.Insert(t, "chat_wakeup", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    ws,
		"chat_session_id": sessionID,
		"agent_id":        agentA,
		"requester_id":    owner,
		"title":           "Owner wakeup",
		"instruction":     "Report to owner",
		"kind":            "at",
		"fire_at":         time.Now().Add(time.Hour),
		"next_eval_at":    time.Now().Add(time.Hour),
		"expires_at":      time.Now().Add(2 * time.Hour),
	})
	wTeammateID := fx.Insert(t, "chat_wakeup", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    ws,
		"chat_session_id": sessionID,
		"agent_id":        agentA,
		"requester_id":    teammate,
		"title":           "Teammate wakeup",
		"instruction":     "Report to teammate",
		"kind":            "at",
		"fire_at":         time.Now().Add(time.Hour),
		"next_eval_at":    time.Now().Add(time.Hour),
		"expires_at":      time.Now().Add(2 * time.Hour),
	})
	fx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": sessionID,
		"role":            "user",
		"content":         "Stale wakeup input",
		"task_id":         taskAStaleWakeup,
		"message_kind":    protocol.ChatMessageKindWakeup,
		"wakeup_id":       wOwnerID,
	})

	// Swap session to Lead B with B's own resume session and work_dir.
	fx.Exec(t, `UPDATE chat_session SET agent_id = $2, session_id = 'sess-b-active', work_dir = '/work/b-active' WHERE id = $1`, sessionID, agentB)

	flags := projectWorkbenchFlags(ws)
	taskSvc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), FeatureFlags: flags}
	wakeupSvc := &ChatWakeupService{Tasks: taskSvc}

	// 1. Reauthorize wakeups after Lead swap.
	if err := wakeupSvc.ReauthorizeForAgentSwap(ctx, util.MustParseUUID(sessionID)); err != nil {
		t.Fatalf("ReauthorizeForAgentSwap: %v", err)
	}
	wOwner, err := q.GetChatWakeup(ctx, util.MustParseUUID(wOwnerID))
	if err != nil {
		t.Fatal(err)
	}
	if wOwner.Status != "active" || util.UUIDToString(wOwner.AgentID) != agentB {
		t.Fatalf("owner wakeup after swap = status:%q agent:%s, want active / %s", wOwner.Status, util.UUIDToString(wOwner.AgentID), agentB)
	}
	wMate, err := q.GetChatWakeup(ctx, util.MustParseUUID(wTeammateID))
	if err != nil {
		t.Fatal(err)
	}
	if wMate.Status != "failed" || wMate.EndReason.String != "permission_revoked" {
		t.Fatalf("teammate wakeup after swap = status:%q reason:%q, want failed / permission_revoked", wMate.Status, wMate.EndReason.String)
	}

	// 2. Agent A completes late -> B's chat_session pointer MUST stay intact; A's state saved per-agent.
	resBytes, _ := json.Marshal(map[string]any{"output": "Late reply from A"})
	if _, err := taskSvc.CompleteTask(ctx, util.MustParseUUID(taskAComplete), resBytes, "sess-a-late", "/work/a-late", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask (late A): %v", err)
	}
	sess, err := q.GetChatSession(ctx, util.MustParseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	if util.UUIDToString(sess.AgentID) != agentB || sess.SessionID.String != "sess-b-active" || sess.WorkDir.String != "/work/b-active" {
		t.Fatalf("late A completion clobbered B's chat_session: agent=%s session_id=%q work_dir=%q",
			util.UUIDToString(sess.AgentID), sess.SessionID.String, sess.WorkDir.String)
	}
	stateA, err := q.GetChatSessionAgentState(ctx, db.GetChatSessionAgentStateParams{
		ChatSessionID: util.MustParseUUID(sessionID),
		AgentID:       util.MustParseUUID(agentA),
	})
	if err != nil {
		t.Fatalf("expected isolated chat_session_agent_state for A: %v", err)
	}
	if stateA.SessionID.String != "sess-a-late" || stateA.WorkDir.String != "/work/a-late" {
		t.Fatalf("agent A isolated state = session_id:%q work_dir:%q, want sess-a-late / /work/a-late",
			stateA.SessionID.String, stateA.WorkDir.String)
	}

	// 3. Agent A fails late -> B's chat_session pointer STILL intact.
	if _, err := taskSvc.FailTask(ctx, util.MustParseUUID(taskAFail), "late failure", "sess-a-fail", "/work/a-fail", "", "", false, "", ""); err != nil {
		t.Fatalf("FailTask (late A): %v", err)
	}
	sess, _ = q.GetChatSession(ctx, util.MustParseUUID(sessionID))
	if sess.SessionID.String != "sess-b-active" || sess.WorkDir.String != "/work/b-active" {
		t.Fatalf("late A failure clobbered B's chat_session: session_id=%q work_dir=%q", sess.SessionID.String, sess.WorkDir.String)
	}

	// 4. Stale queued wakeup task for A is rejected at CheckClaim.
	staleTask, err := q.GetAgentTask(ctx, util.MustParseUUID(taskAStaleWakeup))
	if err != nil {
		t.Fatal(err)
	}
	if err := wakeupSvc.CheckClaim(ctx, staleTask); !errors.Is(err, ErrChatWakeupClaimForbidden) {
		t.Fatalf("CheckClaim(stale A wakeup) = %v, want ErrChatWakeupClaimForbidden", err)
	}
}

// TestChatWakeup_PrivateProjectProgressAndClaimGuards verifies Must-fix #3:
//   - ComputeChatWakeupProgress returns titles when principals have access, and
//     omits (nil) progress after a watched issue's private project revokes access.
//   - WakeNow refuses and process fails with access_lost after revocation.
//   - CheckClaim refuses a queued project_kickoff task after private project access is revoked.
func TestChatWakeup_PrivateProjectProgressAndClaimGuards(t *testing.T) {
	ctx := context.Background()
	pool := sharedTestPool(t)
	q := db.New(pool)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())

	owner := fx.User(t, "Priv Owner", "priv-owner-"+suffix+"@example.test")
	viewer := fx.User(t, "Priv Viewer", "priv-viewer-"+suffix+"@example.test")
	ws := fx.Workspace(t, "Priv WS", "priv-ws-"+suffix, testutil.Cols{"issue_prefix": "PV"})
	fx.UserID, fx.WorkspaceID = owner, ws
	fx.Member(t, ws, owner, "owner")
	fx.Member(t, ws, viewer, "member")

	rt := fx.Runtime(t, "Priv RT", testutil.Cols{"owner_id": owner, "status": "online"})
	agent := fx.Agent(t, "Priv Lead", rt, testutil.Cols{"owner_id": owner, "visibility": "workspace", "permission_mode": "public_to"})
	fx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": ws})

	privProjectID := fx.Project(t, "Secret Project", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
	fx.InsertNoID(t, "project_member", testutil.Cols{"workspace_id": ws, "project_id": privProjectID, "user_id": owner}, "project_id = $1 AND user_id = $2", privProjectID, owner)
	fx.InsertNoID(t, "project_member", testutil.Cols{"workspace_id": ws, "project_id": privProjectID, "user_id": viewer}, "project_id = $1 AND user_id = $2", privProjectID, viewer)

	issueID := fx.Issue(t, "Top Secret Milestone", testutil.Cols{"project_id": privProjectID, "status": "in_progress"})
	sessionID := fx.ChatSession(t, agent, testutil.Cols{
		"creator_id":      viewer,
		"project_id":      privProjectID,
		"is_project_main": true,
	})
	fx.Exec(t, `UPDATE project SET lead_agent_id = $2, chat_session_id = $3 WHERE id = $1`, privProjectID, agent, sessionID)
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM chat_wakeup WHERE chat_session_id = $1`, sessionID)
		pool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id = $1`, sessionID)
		pool.Exec(ctx, `DELETE FROM agent_task_queue WHERE chat_session_id = $1`, sessionID)
	})

	condRaw, _ := json.Marshal(ChatWakeupCondition{
		Type:     "issues",
		IssueIDs: []string{issueID},
		State:    "ready",
	})
	wakeupID := fx.Insert(t, "chat_wakeup", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    ws,
		"chat_session_id": sessionID,
		"agent_id":        agent,
		"requester_id":    viewer,
		"title":           "Watch secret issue",
		"instruction":     "Summarize secret issue",
		"kind":            "condition",
		"condition":       string(condRaw),
		"next_eval_at":    time.Now().Add(-time.Minute),
		"expires_at":      time.Now().Add(time.Hour),
	})

	flags := projectWorkbenchFlags(ws)
	taskSvc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), FeatureFlags: flags}
	wakeupSvc := &ChatWakeupService{Tasks: taskSvc}

	// While viewer is a member, progress returns the watched issue.
	prog, err := wakeupSvc.ComputeChatWakeupProgress(ctx, util.MustParseUUID(ws), condRaw, util.MustParseUUID(viewer), util.MustParseUUID(owner))
	if err != nil {
		t.Fatalf("ComputeChatWakeupProgress (authorized): %v", err)
	}
	if prog == nil || len(prog.Items) != 1 || prog.Items[0].Title != "Top Secret Milestone" {
		t.Fatalf("authorized progress = %+v, want 1 item with title", prog)
	}

	// Revoke viewer's membership in the private project.
	fx.Exec(t, `DELETE FROM project_member WHERE project_id = $1 AND user_id = $2`, privProjectID, viewer)

	// 1. Progress MUST now be nil (no title leak!).
	progAfter, err := wakeupSvc.ComputeChatWakeupProgress(ctx, util.MustParseUUID(ws), condRaw, util.MustParseUUID(viewer), util.MustParseUUID(owner))
	if err != nil {
		t.Fatalf("ComputeChatWakeupProgress (revoked): %v", err)
	}
	if progAfter != nil {
		t.Fatalf("revoked progress leaked data: %+v", progAfter)
	}

	// 2. WakeNow MUST fail and enqueue 0 tasks.
	if _, err := wakeupSvc.WakeNow(ctx, util.MustParseUUID(sessionID), util.MustParseUUID(wakeupID), util.MustParseUUID(viewer)); err == nil {
		t.Fatal("WakeNow succeeded after private project access revocation, want error")
	}
	if n := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1`, sessionID); n != 0 {
		t.Fatalf("revoked WakeNow enqueued %d tasks, want 0", n)
	}

	// 3. Scheduler process MUST end the wakeup as failed (access_lost).
	if err := wakeupSvc.process(ctx, util.MustParseUUID(wakeupID)); err != nil {
		t.Fatalf("process (revoked): %v", err)
	}
	wAfter, err := q.GetChatWakeup(ctx, util.MustParseUUID(wakeupID))
	if err != nil {
		t.Fatal(err)
	}
	if wAfter.Status != "failed" || wAfter.EndReason.String != "access_lost" {
		t.Fatalf("revoked wakeup status=%q reason=%q, want failed/access_lost", wAfter.Status, wAfter.EndReason.String)
	}

	// 4. Queued project_kickoff task MUST be rejected at CheckClaim after revocation.
	kickoffCtx, _ := json.Marshal(map[string]any{"project_kickoff": true, "project_id": privProjectID})
	kickoffTaskID := fx.Task(t, agent, testutil.Cols{
		"runtime_id":      rt,
		"chat_session_id": sessionID,
		"status":          "queued",
		"context":         string(kickoffCtx),
	})
	kickoffTask, err := q.GetAgentTask(ctx, util.MustParseUUID(kickoffTaskID))
	if err != nil {
		t.Fatal(err)
	}
	if err := wakeupSvc.CheckClaim(ctx, kickoffTask); !errors.Is(err, ErrChatWakeupClaimForbidden) {
		t.Fatalf("CheckClaim(revoked kickoff) = %v, want ErrChatWakeupClaimForbidden", err)
	}
}

// TestAutopilotChatTurn_SettlementAndTargetGuards verifies Must-fix #4 and #5:
//   - chat_turn task carries autopilot_run_id and settles autopilot_run across all 4
//     terminal paths: completed, silent empty-text completion, failed, cancelled.
//   - Workspace flag disabled skips dispatch cleanly.
//   - Ordinary non-project chat session target is rejected.
//   - Unauthorized actual Lead Agent is rejected without falling back to session.creator_id.
func TestAutopilotChatTurn_SettlementAndTargetGuards(t *testing.T) {
	ctx := context.Background()
	fx, owner := newPrincipalFixture(t)
	teammate := fx.member(t, "chat-turn-mate")

	flags := projectWorkbenchFlags(fx.WorkspaceID)
	bus := events.New()
	fx.svc.Bus = bus
	fx.svc.TaskSvc.Bus = bus
	fx.svc.TaskSvc.FeatureFlags = flags
	q := fx.q

	// Mirror cmd/server/autopilot_listeners.go so real task terminal events
	// settle linked autopilot_run rows through SyncRunFromTask.
	settleListener := func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		taskID, _ := payload["task_id"].(string)
		if taskID == "" {
			return
		}
		task, err := q.GetAgentTask(ctx, util.MustParseUUID(taskID))
		if err == nil && task.AutopilotRunID.Valid {
			fx.svc.SyncRunFromTask(ctx, task)
		}
	}
	bus.Subscribe(protocol.EventTaskCompleted, settleListener)
	bus.Subscribe(protocol.EventTaskFailed, settleListener)
	bus.Subscribe(protocol.EventTaskCancelled, settleListener)

	rt := fx.Runtime(t, "AP Chat RT", testutil.Cols{"owner_id": owner, "status": "online"})
	leadAgent := fx.Agent(t, "AP Chat Lead", rt, testutil.Cols{"owner_id": owner, "visibility": "workspace", "permission_mode": "public_to"})
	fx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": leadAgent, "target_type": "workspace", "target_id": fx.WorkspaceID})

	projectID := fx.Project(t, "AP Workbench Project")
	mainChatID := fx.ChatSession(t, leadAgent, testutil.Cols{
		"creator_id":      owner,
		"project_id":      projectID,
		"is_project_main": true,
	})
	ordinaryChatID := fx.ChatSession(t, leadAgent, testutil.Cols{
		"creator_id":      owner,
		"is_project_main": false,
	})
	fx.Exec(t, `UPDATE project SET lead_agent_id = $2, chat_session_id = $3 WHERE id = $1`, projectID, leadAgent, mainChatID)
	t.Cleanup(func() {
		fx.Pool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id IN ($1, $2)`, mainChatID, ordinaryChatID)
		fx.Pool.Exec(ctx, `DELETE FROM agent_task_queue WHERE chat_session_id IN ($1, $2)`, mainChatID, ordinaryChatID)
	})

	apID, triggerID := fx.autopilotWithTrigger(t, leadAgent, owner, owner)
	fx.Exec(t, `UPDATE autopilot SET execution_mode = 'chat_turn', project_id = $2, target_chat_session_id = $3 WHERE id = $1`,
		apID, projectID, mainChatID)

	dispatchAndGetTask := func(t *testing.T) (db.AutopilotRun, db.AgentTaskQueue) {
		t.Helper()
		run := fx.dispatch(t, apID, triggerID)
		if run.Status != "running" || !run.TaskID.Valid {
			t.Fatalf("expected running autopilot_run with task_id, got status=%q reason=%q task_id.Valid=%v",
				run.Status, run.FailureReason.String, run.TaskID.Valid)
		}
		task, err := q.GetAgentTask(ctx, run.TaskID)
		if err != nil {
			t.Fatalf("load task: %v", err)
		}
		if !task.AutopilotRunID.Valid || task.AutopilotRunID != run.ID {
			t.Fatalf("chat_turn task missing autopilot_run_id: got %v, want %v", task.AutopilotRunID, run.ID)
		}
		fx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, util.UUIDToString(task.ID))
		return *run, task
	}

	// 1. Normal completion -> autopilot_run becomes completed.
	run1, task1 := dispatchAndGetTask(t)
	res1, _ := json.Marshal(map[string]any{"output": "All 3 issues on track."})
	if _, err := fx.svc.TaskSvc.CompleteTask(ctx, task1.ID, res1, "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask (normal): %v", err)
	}
	gotRun1, _ := q.GetAutopilotRun(ctx, run1.ID)
	if gotRun1.Status != "completed" {
		t.Fatalf("normal completion autopilot_run status = %q, want completed", gotRun1.Status)
	}

	// 2. Silent empty-text completion -> hidden project_checkin input deleted AND autopilot_run becomes completed.
	run2, task2 := dispatchAndGetTask(t)
	res2, _ := json.Marshal(map[string]any{"output": ""})
	if _, err := fx.svc.TaskSvc.CompleteTask(ctx, task2.ID, res2, "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask (silent): %v", err)
	}
	gotRun2, _ := q.GetAutopilotRun(ctx, run2.ID)
	if gotRun2.Status != "completed" {
		t.Fatalf("silent completion autopilot_run status = %q, want completed", gotRun2.Status)
	}
	if n := fx.Count(t, `SELECT count(*) FROM chat_message WHERE task_id = $1`, util.UUIDToString(task2.ID)); n != 0 {
		t.Fatalf("silent completion left %d chat_message rows for task, want 0", n)
	}

	// 3. Failed task -> autopilot_run becomes failed.
	run3, task3 := dispatchAndGetTask(t)
	if _, err := fx.svc.TaskSvc.FailTask(ctx, task3.ID, "provider timeout", "", "", "", "", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	gotRun3, _ := q.GetAutopilotRun(ctx, run3.ID)
	if gotRun3.Status != "failed" {
		t.Fatalf("failed task autopilot_run status = %q, want failed", gotRun3.Status)
	}

	// 4. Cancelled task -> autopilot_run becomes failed.
	run4, task4 := dispatchAndGetTask(t)
	if _, err := fx.svc.TaskSvc.CancelTask(ctx, task4.ID); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	gotRun4, _ := q.GetAutopilotRun(ctx, run4.ID)
	if gotRun4.Status != "failed" {
		t.Fatalf("cancelled task autopilot_run status = %q, want failed", gotRun4.Status)
	}

	// 5. Ordinary chat session target -> skipped, 0 tasks enqueued.
	fx.Exec(t, `UPDATE autopilot SET target_chat_session_id = $2 WHERE id = $1`, apID, ordinaryChatID)
	runOrd := fx.dispatch(t, apID, triggerID)
	if runOrd.Status != "skipped" {
		t.Fatalf("ordinary chat target status = %q, want skipped", runOrd.Status)
	}
	fx.Exec(t, `UPDATE autopilot SET target_chat_session_id = $2 WHERE id = $1`, apID, mainChatID)

	// 6. Workspace flag off -> skipped.
	fx.svc.TaskSvc.FeatureFlags = projectWorkbenchFlags()
	runOff := fx.dispatch(t, apID, triggerID)
	if runOff.Status != "skipped" {
		t.Fatalf("flag-off chat_turn status = %q, want skipped", runOff.Status)
	}
	fx.svc.TaskSvc.FeatureFlags = flags

	// 7. Actual Lead swapped to a private agent owned by teammate -> owner cannot invoke -> skipped.
	teammateAgent := fx.privateAgentOwnedBy(t, teammate, "chat-turn-priv")
	fx.Exec(t, `UPDATE project SET lead_agent_id = $2 WHERE id = $1`, projectID, teammateAgent)
	fx.Exec(t, `UPDATE chat_session SET agent_id = $2 WHERE id = $1`, mainChatID, teammateAgent)
	runPriv := fx.dispatch(t, apID, triggerID)
	if runPriv.Status != "skipped" {
		t.Fatalf("unauthorized actual Lead status = %q, want skipped", runPriv.Status)
	}
}

// TestProjectWakeup_FeatureFlagOffBlocksProjectMainPreservesOrdinaryChat verifies
// Round-2 Must-fix #2:
//   - Turning project_workbench_v0 off blocks due Tick, WakeNow, and CheckClaim
//     for wakeups on a Project main chat (no early return bypassing the flag).
//   - Ordinary non-project Agent Chat wakeups continue to fire, WakeNow, and
//     pass CheckClaim normally when project_workbench_v0 is off.
func TestProjectWakeup_FeatureFlagOffBlocksProjectMainPreservesOrdinaryChat(t *testing.T) {
	ctx := context.Background()
	pool := sharedTestPool(t)
	q := db.New(pool)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())

	owner := fx.User(t, "Flag Wakeup Owner", "flag-wk-"+suffix+"@example.test")
	ws := fx.Workspace(t, "Flag Wakeup WS", "flag-wk-"+suffix, testutil.Cols{"issue_prefix": "FW"})
	fx.UserID, fx.WorkspaceID = owner, ws
	fx.Member(t, ws, owner, "owner")
	rt := fx.Runtime(t, "Flag Wakeup RT", testutil.Cols{"owner_id": owner, "status": "online"})
	agent := fx.Agent(t, "Flag Wakeup Lead", rt, testutil.Cols{"owner_id": owner})

	projectID := fx.Project(t, "Flag Wakeup Project")
	projSessionID := fx.ChatSession(t, agent, testutil.Cols{
		"creator_id":      owner,
		"project_id":      projectID,
		"is_project_main": true,
	})
	fx.Exec(t, `UPDATE project SET lead_agent_id = $2, chat_session_id = $3 WHERE id = $1`, projectID, agent, projSessionID)

	ordinarySessionID := fx.ChatSession(t, agent, testutil.Cols{
		"creator_id":      owner,
		"is_project_main": false,
	})
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM chat_wakeup WHERE chat_session_id IN ($1, $2)`, projSessionID, ordinarySessionID)
		pool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id IN ($1, $2)`, projSessionID, ordinarySessionID)
		pool.Exec(ctx, `DELETE FROM agent_task_queue WHERE chat_session_id IN ($1, $2)`, projSessionID, ordinarySessionID)
	})

	dueAt := time.Now().UTC().Add(-time.Minute)
	projWakeupID := fx.Insert(t, "chat_wakeup", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    ws,
		"chat_session_id": projSessionID,
		"agent_id":        agent,
		"requester_id":    owner,
		"title":           "Project wakeup due",
		"instruction":     "Report project status",
		"kind":            "at",
		"fire_at":         dueAt,
		"next_eval_at":    dueAt,
		"expires_at":      dueAt,
	})
	ordinaryWakeupID := fx.Insert(t, "chat_wakeup", testutil.Cols{
		"id":              uuid.NewString(),
		"workspace_id":    ws,
		"chat_session_id": ordinarySessionID,
		"agent_id":        agent,
		"requester_id":    owner,
		"title":           "Ordinary chat wakeup due",
		"instruction":     "Report ordinary chat status",
		"kind":            "at",
		"fire_at":         dueAt,
		"next_eval_at":    dueAt,
		"expires_at":      dueAt,
	})

	// Seed pre-existing queued wakeup tasks to test CheckClaim directly too.
	projQueuedTaskID := fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "chat_session_id": projSessionID, "status": "queued"})
	fx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id = id WHERE id = $1`, projQueuedTaskID)
	fx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": projSessionID,
		"role":            "user",
		"content":         "Queued project wakeup",
		"task_id":         projQueuedTaskID,
		"message_kind":    protocol.ChatMessageKindWakeup,
		"wakeup_id":       projWakeupID,
	})

	// Turn project_workbench_v0 OFF for this workspace.
	disabledFlags := projectWorkbenchFlags()
	taskSvc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), FeatureFlags: disabledFlags}
	wkSvc := &ChatWakeupService{Tasks: taskSvc}

	// 1. Due process() on project main wakeup -> defers without firing or enqueuing.
	if err := wkSvc.process(ctx, util.MustParseUUID(projWakeupID)); err != nil {
		t.Fatalf("process(project wakeup, flag off): %v", err)
	}
	pw, err := q.GetChatWakeup(ctx, util.MustParseUUID(projWakeupID))
	if err != nil {
		t.Fatal(err)
	}
	if pw.Status != "active" || pw.LastTaskID.Valid {
		t.Fatalf("flag-off project wakeup fired: status=%q last_task_id.Valid=%v", pw.Status, pw.LastTaskID.Valid)
	}
	if !pw.NextEvalAt.Time.After(time.Now()) {
		t.Fatalf("flag-off project wakeup did not defer next_eval_at: %v", pw.NextEvalAt.Time)
	}

	// 2. WakeNow() on project main wakeup -> ErrChatWakeupFeatureDisabled.
	if _, err := wkSvc.WakeNow(ctx, util.MustParseUUID(projSessionID), util.MustParseUUID(projWakeupID), util.MustParseUUID(owner)); !errors.Is(err, ErrChatWakeupFeatureDisabled) {
		t.Fatalf("WakeNow(project wakeup, flag off) = %v, want ErrChatWakeupFeatureDisabled", err)
	}

	// 3. CheckClaim() on queued project main wakeup task -> ErrChatWakeupClaimForbidden.
	projTask, err := q.GetAgentTask(ctx, util.MustParseUUID(projQueuedTaskID))
	if err != nil {
		t.Fatal(err)
	}
	if err := wkSvc.CheckClaim(ctx, projTask); !errors.Is(err, ErrChatWakeupClaimForbidden) {
		t.Fatalf("CheckClaim(project wakeup, flag off) = %v, want ErrChatWakeupClaimForbidden", err)
	}

	// 4. Ordinary Agent Chat wakeup still fires AND passes CheckClaim with flag off.
	if err := wkSvc.process(ctx, util.MustParseUUID(ordinaryWakeupID)); err != nil {
		t.Fatalf("process(ordinary wakeup, flag off): %v", err)
	}
	ow, err := q.GetChatWakeup(ctx, util.MustParseUUID(ordinaryWakeupID))
	if err != nil {
		t.Fatal(err)
	}
	if ow.Status != "fired" || !ow.LastTaskID.Valid {
		t.Fatalf("ordinary chat wakeup should still fire with workbench flag off: status=%q last_task_id.Valid=%v", ow.Status, ow.LastTaskID.Valid)
	}
	ordTask, err := q.GetAgentTask(ctx, ow.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wkSvc.CheckClaim(ctx, ordTask); err != nil {
		t.Fatalf("CheckClaim(ordinary wakeup, flag off) = %v, want nil", err)
	}
}

// TestProjectCheckin_ConcurrentWithSendDirectChatMessageNoDeadlock verifies
// Round-2 Must-fix #3: racing ProjectCheckinService.Tick() against
// TaskService.SendDirectChatMessage() on the same project main session must
// never hit PostgreSQL deadlock 40P01 because both lock chat_session before agent.
func TestProjectCheckin_ConcurrentWithSendDirectChatMessageNoDeadlock(t *testing.T) {
	ctx := context.Background()
	pool := sharedTestPool(t)
	q := db.New(pool)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())

	owner := fx.User(t, "Deadlock Owner", "dl-owner-"+suffix+"@example.test")
	ws := fx.Workspace(t, "Deadlock WS", "dl-ws-"+suffix, testutil.Cols{"issue_prefix": "DL"})
	fx.UserID, fx.WorkspaceID = owner, ws
	fx.Member(t, ws, owner, "owner")
	rt := fx.Runtime(t, "Deadlock RT", testutil.Cols{"owner_id": owner, "status": "online"})
	agentID := fx.Agent(t, "Deadlock Lead", rt, testutil.Cols{"owner_id": owner})

	projectID := fx.Project(t, "Concurrent Checkin Project", testutil.Cols{"description": "Overview v0"})
	sessionID := fx.ChatSession(t, agentID, testutil.Cols{
		"creator_id":      owner,
		"project_id":      projectID,
		"is_project_main": true,
	})
	fx.Exec(t, `
		UPDATE project
		SET lead_agent_id = $2,
		    chat_session_id = $3,
		    checkin_enabled = true,
		    checkin_interval_seconds = 3600
		WHERE id = $1`, projectID, agentID, sessionID)
	t.Cleanup(func() {
		pool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id = $1`, sessionID)
		pool.Exec(ctx, `DELETE FROM agent_task_queue WHERE chat_session_id = $1`, sessionID)
	})

	flags := projectWorkbenchFlags(ws)
	taskSvc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), FeatureFlags: flags}
	checkinSvc := &ProjectCheckinService{Tasks: taskSvc, FeatureFlags: flags}

	sess, err := q.GetChatSession(ctx, util.MustParseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	ag, err := q.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}

	for round := 0; round < 10; round++ {
		// Reset idle state and introduce an Overview change + due check-in.
		fx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE chat_session_id = $1 AND status IN ('queued','dispatched','running','deferred')`, sessionID)
		fx.Exec(t, `
			UPDATE project
			SET description = $2,
			    overview_updated_at = now(),
			    checkin_enabled = true,
			    checkin_next_at = now() - interval '1 minute',
			    checkin_last_checked_at = now() - interval '10 minutes'
			WHERE id = $1`, projectID, fmt.Sprintf("Overview round %d", round))

		start := make(chan struct{})
		var wg sync.WaitGroup
		var checkinErr, sendErr error

		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			checkinErr = checkinSvc.processProject(ctx, util.MustParseUUID(projectID))
		}()
		go func() {
			defer wg.Done()
			<-start
			_, sendErr = taskSvc.SendDirectChatMessage(
				ctx,
				sess,
				ag,
				util.MustParseUUID(owner),
				fmt.Sprintf("Concurrent user message round %d", round),
				nil,
				"member",
				util.MustParseUUID(owner),
			)
		}()
		close(start)
		wg.Wait()

		if checkinErr != nil {
			t.Fatalf("round %d: concurrent tickProject failed (possible 40P01 deadlock): %v", round, checkinErr)
		}
		if sendErr != nil {
			t.Fatalf("round %d: concurrent SendDirectChatMessage failed (possible 40P01 deadlock): %v", round, sendErr)
		}
	}
}
