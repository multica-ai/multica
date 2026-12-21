package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestChatForkDeleteGuardDoesNotBlockAccountCleanup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, sourceFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("source_first=%t", sourceFirst), func(t *testing.T) {
			ctx := t.Context()
			source, child, task := queuedNativeFork(t)
			req := chatPendingCtxAs(t, withURLParam(newRequest(http.MethodDelete, "/", nil), "sessionId", uuidToString(source.ID)), testUserID)
			testutil.Call(t, testHandler.DeleteChatSession, req).Want(http.StatusConflict)

			// Account cleanup must cancel initialization and remove the chats in
			// either order, rather than inherit the interactive delete guard.
			chats := []db.ChatSession{child, source}
			if sourceFirst {
				chats = []db.ChatSession{source, child}
			}
			for _, chat := range chats {
				tx, err := testPool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := service.DeleteChatSessionRows(ctx, testHandler.Queries.WithTx(tx), chat); err != nil {
					_ = tx.Rollback(ctx)
					t.Fatal(err)
				}
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []pgtype.UUID{source.ID, child.ID} {
				if _, err := testHandler.Queries.GetChatSession(ctx, id); !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("chat remained after account cleanup: %v", err)
				}
			}
			cancelled, err := testHandler.Queries.GetAgentTask(ctx, task.ID)
			if err != nil || cancelled.Status != "cancelled" {
				t.Fatalf("pending fork task status=%s error=%v", cancelled.Status, err)
			}
		})
	}
}

func queuedNativeFork(t *testing.T) (db.ChatSession, db.ChatSession, db.AgentTaskQueue) {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	dbfx.Exec(t, `UPDATE agent_runtime SET provider='codex', metadata=$1 WHERE id=$2`,
		[]byte(`{"capabilities":["codex-chat-fork-v1"]}`), runtimeID)
	sourceID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "session_id": "source-session",
	})
	source, err := testHandler.Queries.GetChatSession(ctx, parseUUID(sourceID))
	if err != nil {
		t.Fatal(err)
	}
	child, task, err := testHandler.queueChatFork(ctx, source, source.CreatorID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE id=$1`, task.ID)
		dbfx.Exec(t, `DELETE FROM chat_session WHERE id=$1`, child.ID)
	})
	return source, child, task
}

func TestPendingChatForkRejectsBeforeWaitingForAgent(t *testing.T) {
	source, _, _ := queuedNativeFork(t)
	ctx := t.Context()
	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(context.Background())
	if _, err := testHandler.Queries.WithTx(holder).GetAgentForClaimUpdate(ctx, source.AgentID); err != nil {
		t.Fatal(err)
	}
	holderPID := holderBackendPID(t, ctx, holder)
	done := make(chan error, 1)
	go func() {
		_, _, err := testHandler.queueChatFork(ctx, source, source.CreatorID)
		done <- err
	}()
	blocked, rejected := forkWaiter(t, holderPID, done)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if blocked {
		rejected = <-done
	}
	if !errors.Is(rejected, errChatForkUnavailable) {
		t.Fatalf("pending fork returned %v", rejected)
	}
	if blocked {
		t.Fatal("pending fork waited for the agent while holding its source chat row")
	}
}

func forkWaiter(t *testing.T, holderPID int, done <-chan error) (bool, error) {
	t.Helper()
	ctx := t.Context()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return false, err
		case <-tick.C:
			// Inspect only waiters on this fixture's transaction. The test
			// timeout bounds a hang; correctness has no short wall-clock limit.
			var blocked bool
			dbfx.QueryRow(t, `SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE datname=current_database() AND $1=ANY(pg_blocking_pids(pid))
			)`, holderPID).Scan(&blocked)
			if blocked {
				return true, nil
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestChatForkWaitsForWorkspaceBeforeLockingSource(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	ws := dbfx.Workspace(t, "Chat fork", "chat-fork-"+uuid.NewString())
	fx := testutil.New(testPool, ws, testUserID)
	fx.Member(t, ws, testUserID, "owner")
	runtime := fx.Runtime(t, "Codex", testutil.Cols{
		"provider": "codex", "runtime_mode": "local",
		"metadata": []byte(`{"capabilities":["codex-chat-fork-v1"]}`),
	})
	agent := fx.Agent(t, "Fork", runtime)
	id := fx.ChatSession(t, agent, testutil.Cols{"runtime_id": runtime, "session_id": "source-session"})
	source, err := testHandler.Queries.GetChatSession(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	holder, pid := beginLockHolder(t)
	if _, err := db.New(holder).LockWorkspaceForDelete(ctx, source.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := testHandler.queueChatFork(ctx, source, source.CreatorID)
		done <- err
	}()
	if blocked, err := forkWaiter(t, pid, done); !blocked {
		t.Fatalf("fork did not wait for workspace teardown: %v", err)
	}
	// Teardown must still be able to lock the source while the fork waits.
	if _, err := holder.Exec(ctx, `SELECT id FROM chat_session WHERE id=$1 FOR UPDATE NOWAIT`, source.ID); err != nil {
		_ = holder.Rollback(ctx)
		<-done
		t.Fatalf("fork locked the source before the workspace: %v", err)
	}
	if _, err := holder.Exec(ctx, testutil.DeleteWorkspaceByID, source.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("fork after workspace teardown returned %v", err)
	}
}

func TestChatForkBulkCancelLocksSessionBeforeTask(t *testing.T) {
	source, _, task := queuedNativeFork(t)
	ctx := t.Context()
	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(context.Background())
	// Hold the first lock a daemon reporting completion takes.
	if _, err := db.New(holder).LockChatSessionForTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	pid := holderBackendPID(t, ctx, holder)
	done := make(chan error, 1)
	go func() {
		_, err := testHandler.TaskService.CancelTasksForAgent(ctx, source.AgentID)
		done <- err
	}()
	if blocked, err := forkWaiter(t, pid, done); !blocked {
		t.Fatalf("bulk cancellation did not wait for the destination: %v", err)
	}
	// A blocked canceller holding the task row would deadlock completion.
	_, lockErr := holder.Exec(ctx, `SELECT id FROM agent_task_queue WHERE id=$1 FOR UPDATE NOWAIT`, task.ID)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if lockErr != nil {
		t.Fatalf("bulk cancellation locked the task before the destination: %v", lockErr)
	}
	stored, err := testHandler.Queries.GetAgentTask(ctx, task.ID)
	if err != nil || stored.Status != "cancelled" || stored.ChatSessionID.Valid || !stored.TranscriptPurgedAt.Valid {
		t.Fatalf("bulk cancellation did not settle the fork: status=%s err=%v", stored.Status, err)
	}
}

func TestChatForkReservationAndPublication(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	sourceID := parseUUID(dbfx.ChatSession(t, agentID, testutil.Cols{"runtime_id": runtimeID, "session_id": "source-session"}))
	destinationID := parseUUID("019fe3de-56a2-7792-8913-ee53664dfa0e")
	taskID := parseUUID("019fe3de-56a2-7792-8913-ee53664dfa0f")
	tx, err := dbfx.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if _, err := q.LockChatSessionForEnqueue(ctx, sourceID); err != nil {
		t.Fatal(err)
	}

	reserve := db.ReserveChatForkSnapshotParams{SourceChatID: sourceID, TaskID: taskID,
		WorkspaceID: parseUUID(dbfx.WorkspaceID), CreatorID: parseUUID(dbfx.UserID)}
	source, err := q.ReserveChatForkSnapshot(ctx, reserve)
	if err != nil || source.ForkSnapshotTaskID != taskID || source.SessionID.String != "source-session" {
		t.Fatalf("reserve source=%+v error=%v", source, err)
	}
	if _, err := q.ReserveChatForkSnapshot(ctx, reserve); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("duplicate reservation returned %v", err)
	}
	child, err := q.CreatePendingChatFork(ctx, db.CreatePendingChatForkParams{SourceChatID: sourceID, DestinationChatID: destinationID, TaskID: taskID})
	if err != nil || child.SessionID.Valid || child.ForkedFromChatID != sourceID {
		t.Fatalf("pending child=%+v error=%v", child, err)
	}
	public := db.GetPublicChatSessionInWorkspaceParams{ID: destinationID, WorkspaceID: reserve.WorkspaceID}
	if _, err := q.GetPublicChatSessionInWorkspace(ctx, public); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("pending destination was exposed: %v", err)
	}
	if _, err := q.GetPendingChatForkSource(ctx, db.GetPendingChatForkSourceParams{DestinationChatID: destinationID, TaskID: taskID}); err != nil {
		t.Fatal(err)
	}
	handler := Handler{Queries: q}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	runtime := db.AgentRuntime{ID: parseUUID(runtimeID), Provider: "codex", RuntimeMode: "local"}
	claimed := db.AgentTaskQueue{ID: taskID, RuntimeID: runtime.ID, AgentID: parseUUID(agentID)}
	var wire AgentTaskResponse
	if _, failure := handler.applyChatForkClaim(req, &claimed, runtime, child, &wire); failure == nil {
		t.Fatal("legacy daemon was given the pending fork")
	}
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityCodexChatForkV1)
	if handled, failure := handler.applyChatForkClaim(req, &claimed, runtime, child, &wire); !handled || failure != nil ||
		wire.CodexChatFork == nil || wire.CodexChatFork.SourceSessionID != "source-session" {
		t.Fatalf("fork claim handled=%v failure=%v descriptor=%+v", handled, failure, wire.CodexChatFork)
	}
	ready, err := q.CompletePendingChatFork(ctx, db.CompletePendingChatForkParams{DestinationChatID: destinationID, TaskID: taskID,
		SessionID: pgtype.Text{String: "child-session", Valid: true}})
	if err != nil || ready.ForkInitializationTaskID.Valid || ready.SessionID.String != "child-session" {
		t.Fatalf("published chat=%+v error=%v", ready, err)
	}
	wire = AgentTaskResponse{}
	if handled, failure := handler.applyChatForkClaim(req, &claimed, runtime, ready, &wire); handled || failure != nil || !wire.RequireNativeResume {
		t.Fatalf("published continuation handled=%v failure=%v strict=%v", handled, failure, wire.RequireNativeResume)
	}
	if _, err := q.GetPublicChatSessionInWorkspace(ctx, public); err != nil {
		t.Fatal(err)
	}
	if count, err := q.ReleaseChatForkSnapshot(ctx, db.ReleaseChatForkSnapshotParams{SourceChatID: sourceID, TaskID: taskID}); err != nil || count != 1 {
		t.Fatalf("release count=%d error=%v", count, err)
	}
	original, err := q.GetChatSession(ctx, sourceID)
	if err != nil || original.ForkSnapshotTaskID.Valid || original.SessionID.String != "source-session" {
		t.Fatalf("original source=%+v error=%v", original, err)
	}
}

func TestQueueChatForkReservesSourceAndQueuesOriginalRuntime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	sourceID := parseUUID(dbfx.ChatSession(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "session_id": "source-session",
	}))
	source, err := testHandler.Queries.GetChatSession(ctx, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := testHandler.queueChatFork(ctx, source, source.CreatorID); !errors.Is(err, errChatForkUnavailable) {
		t.Fatalf("unsupported runtime accepted fork request: %v", err)
	}
	dbfx.Exec(t, `UPDATE agent_runtime SET provider='codex', metadata=$1 WHERE id=$2`,
		[]byte(`{"capabilities":["codex-chat-fork-v1"]}`), runtimeID)
	child, task, err := testHandler.queueChatFork(ctx, source, source.CreatorID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE id=$1`, task.ID)
		dbfx.Exec(t, `DELETE FROM chat_session WHERE id=$1`, child.ID)
	})
	if task.Status != "queued" || task.RuntimeID != source.RuntimeID || task.ChatSessionID != child.ID ||
		child.ForkInitializationTaskID != task.ID {
		t.Fatalf("child=%+v queued task=%+v", child, task)
	}
	if _, _, err := testHandler.queueChatFork(ctx, source, source.CreatorID); !errors.Is(err, errChatForkUnavailable) {
		t.Fatalf("overlapping fork accepted: %v", err)
	}
	if _, err := testHandler.TaskService.EnqueueChatTask(ctx, source, source.CreatorID, false); !errors.Is(err, service.ErrChatSessionForkPending) {
		t.Fatalf("source task enqueue during snapshot returned %v", err)
	}
}

func TestNativeChatForkTerminalReportsSettleReservation(t *testing.T) {
	e := newFKFreeEnv(t)
	ctx := t.Context()
	h, fx := e.h, e.fx
	fx.Exec(t, `UPDATE agent_runtime SET provider='codex', runtime_mode='local', metadata=$1 WHERE id=$2`,
		[]byte(`{"capabilities":["codex-chat-fork-v1"]}`), e.runtimeID)
	for _, name := range []string{"completed", "failed", "cancelled", "removed"} {
		t.Run(name, func(t *testing.T) {
			sourceID := parseUUID(fx.ChatSession(t, e.agentID, testutil.Cols{
				"runtime_id": e.runtimeID, "session_id": "source-session",
			}))
			source, err := h.Queries.GetChatSession(ctx, sourceID)
			if err != nil {
				t.Fatal(err)
			}
			fx.Exec(t, `INSERT INTO chat_message (chat_session_id, role, content, created_at) VALUES
                ($1, 'user', 'original question', now() - interval '2 seconds'),
                ($1, 'assistant', 'original reply', now() - interval '1 second')`, sourceID)
			fx.Exec(t, `INSERT INTO chat_message (chat_session_id, role, content, message_kind) VALUES
                ($1, 'user', 'internal channel command', 'channel_command')`, sourceID)
			attachmentID := fx.Insert(t, "attachment", testutil.Cols{
				"workspace_id": source.WorkspaceID, "chat_session_id": sourceID,
				"uploader_type": "member", "uploader_id": source.CreatorID,
				"filename": "context.txt", "url": "https://cdn.example/context.txt",
				"content_type": "text/plain", "size_bytes": 12,
			})
			fx.Exec(t, `UPDATE attachment SET chat_message_id = (
				SELECT id FROM chat_message WHERE chat_session_id=$2 AND content='original question'
			) WHERE id=$1`, attachmentID, sourceID)
			child, task, err := h.queueChatFork(ctx, source, source.CreatorID)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				fx.Exec(t, `DELETE FROM agent_task_queue WHERE id=$1`, task.ID)
				fx.Exec(t, `DELETE FROM chat_session WHERE id=$1`, child.ID)
			})
			fx.Exec(t, `INSERT INTO chat_message (chat_session_id, role, content, created_at) VALUES
                ($1, 'user', 'later source-only input', now() + interval '1 second')`, sourceID)
			if name != "removed" {
				fx.Exec(t, `UPDATE agent_task_queue SET status='running', started_at=now(), work_dir='private-work' WHERE id=$1`, task.ID)
				fx.Exec(t, `INSERT INTO task_message (task_id, seq, type, content) VALUES ($1,1,'assistant','private log')`, task.ID)
			}
			const childSession = "019fe3de-56a2-7792-8913-ee53664dfa0f"
			switch name {
			case "completed":
				_, transitioned, err := h.TaskService.CompleteTaskWithTransition(ctx, task.ID, nil, childSession, "", "", false, "", "")
				if err != nil || !transitioned {
					t.Fatalf("complete transitioned=%v error=%v", transitioned, err)
				}
				stored, err := h.Queries.GetChatSession(ctx, child.ID)
				if err != nil || stored.ForkInitializationTaskID.Valid || stored.SessionID.String != childSession {
					t.Fatalf("published=%+v error=%v", stored, err)
				}
				messages, err := h.Queries.ListChatMessages(ctx, child.ID)
				if err != nil || len(messages) != 2 || messages[0].Content != "original question" ||
					messages[1].Content != "original reply" || messages[1].TaskID.Valid {
					t.Fatalf("branch history=%+v error=%v", messages, err)
				}
				files := h.groupChatMessageAttachments(ctx, uuidToString(source.WorkspaceID), messages)[uuidToString(messages[0].ID)]
				if len(files) != 1 || files[0].ID != attachmentID || files[0].Filename != "context.txt" {
					t.Fatalf("branch attachment references=%+v, want original attachment %s", files, attachmentID)
				}
				fx.Exec(t, `DELETE FROM attachment WHERE id=$1`, attachmentID)
				if files := h.groupChatMessageAttachments(ctx, uuidToString(source.WorkspaceID), messages); len(files) != 0 {
					t.Fatalf("branch retained deleted attachment: %+v", files)
				}
				if _, err := h.Queries.GetChatMessageByTaskAssistant(ctx, task.ID); !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("fork added an assistant outcome: %v", err)
				}
			case "failed":
				_, transitioned, err := h.TaskService.FailTaskWithTransition(ctx, task.ID, protocol.TaskFailRequest{Error: "fork failed"})
				if err != nil || !transitioned {
					t.Fatalf("fail transitioned=%v error=%v", transitioned, err)
				}
				if _, err := h.Queries.GetChatSession(ctx, child.ID); !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("failed destination is still present: %v", err)
				}
			case "cancelled", "removed":
				var opts service.CancelTaskOptions
				if name == "removed" {
					opts = service.CancelTaskOptions{QueuedOnly: true, QueueAction: "remove", ExpectedChatSession: child.ID}
				}
				result, err := h.TaskService.CancelTaskWithResult(ctx, task.ID, opts)
				if err != nil || result.Task.Status != "cancelled" {
					t.Fatalf("cancel result=%+v error=%v", result, err)
				}
				if _, err := h.Queries.GetChatSession(ctx, child.ID); !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("cancelled destination is still present: %v", err)
				}
				_, transitioned, err := h.TaskService.CompleteTaskWithTransition(ctx, task.ID, nil, childSession, "", "", false, "", "")
				if err != nil || transitioned {
					t.Fatalf("late completion transitioned=%v error=%v", transitioned, err)
				}

			}
			// Re-read through the source's status lookup after the transaction commits.
			stored, err := h.Queries.GetChatForkTask(ctx, db.GetChatForkTaskParams{
				TaskID: task.ID, SourceChatID: sourceID, CreatorID: source.CreatorID,
			})
			want := name
			if name == "removed" {
				want = "cancelled"
			}
			if err != nil || stored.Status != want {
				t.Fatalf("fork status=%q, want %q, error=%v", stored.Status, want, err)
			}
			if name == "completed" {
				if stored.ChatSessionID != child.ID || stored.TranscriptPurgedAt.Valid {
					t.Fatal("completed fork lost its destination or was purged")
				}
			} else {
				if stored.ChatSessionID.Valid {
					t.Error("task still references the discarded fork")
				}
				if !stored.TranscriptPurgedAt.Valid || stored.Error.Valid || stored.WorkDir.Valid ||
					fx.Count(t, "SELECT count(*) FROM task_message WHERE task_id=$1", task.ID) != 0 {
					t.Error("discarded fork retained private run data")
				}
			}
			original, err := h.Queries.GetChatSession(ctx, sourceID)
			if err != nil || original.ForkSnapshotTaskID.Valid || original.SessionID.String != "source-session" {
				t.Fatalf("original=%+v error=%v", original, err)
			}
		})
	}
}

func TestChatForkEndpointsExposeOnlyPublishedDestination(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	dbfx.Exec(t, `UPDATE agent_runtime SET provider='codex', metadata=$1 WHERE id=$2`,
		[]byte(`{"capabilities":["codex-chat-fork-v1"]}`), runtimeID)
	sourceID := dbfx.ChatSession(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "session_id": "source-session",
	})
	dbfx.Exec(t, `UPDATE chat_session SET explicitly_created_at=now() WHERE id=$1`, sourceID)

	post := chatPendingCtxAs(t, withURLParam(newRequest(http.MethodPost, "/forks", nil), "sessionId", sourceID), testUserID)
	var accepted ChatForkResponse
	testutil.Call(t, testHandler.CreateChatFork, post).Want(http.StatusAccepted).JSON(&accepted)
	if accepted.TaskID == "" || accepted.Status != "queued" || accepted.ChatID != "" {
		t.Fatalf("acceptance=%+v", accepted)
	}
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(accepted.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE id=$1`, task.ID)
		dbfx.Exec(t, `DELETE FROM chat_session WHERE id=$1`, task.ChatSessionID)
	})
	statusRequest := func(taskID string) *http.Request {
		req := withURLParam(newRequest(http.MethodGet, "/forks/"+taskID, nil), "sessionId", sourceID)
		chi.RouteContext(req.Context()).URLParams.Add("taskId", taskID)
		return chatPendingCtxAs(t, req, testUserID)
	}
	var pending ChatForkResponse
	testutil.Call(t, testHandler.GetChatFork, statusRequest(accepted.TaskID)).Want(http.StatusOK).JSON(&pending)
	if pending.Status != "queued" || pending.ChatID != "" {
		t.Fatalf("pending status exposed destination: %+v", pending)
	}
	testutil.Call(t, testHandler.GetChatFork, statusRequest("invalid")).Want(http.StatusBadRequest)

	dbfx.Exec(t, `UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1`, task.ID)
	const childSession = "019fe3de-56a2-7792-8913-ee53664dfa0f"
	if _, transitioned, err := testHandler.TaskService.CompleteTaskWithTransition(ctx, task.ID, nil, childSession, "", "", false, "", ""); err != nil || !transitioned {
		t.Fatalf("complete transitioned=%v error=%v", transitioned, err)
	}
	var ready ChatForkResponse
	testutil.Call(t, testHandler.GetChatFork, statusRequest(accepted.TaskID)).Want(http.StatusOK).JSON(&ready)
	if ready.Status != "completed" || ready.ChatID != uuidToString(task.ChatSessionID) {
		t.Fatalf("ready status=%+v", ready)
	}
}
