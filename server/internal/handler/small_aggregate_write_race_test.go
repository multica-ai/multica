package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// parentWriteRace is a child write that used to lean on a foreign key to its
// parent, and the delete path of that parent (MUL-11572).
type parentWriteRace struct {
	name string
	ref  testutil.Reference
	// parent creates a fresh parent row and returns its id.
	parent func(t *testing.T) string
	// deleteInTx runs the delete path's statements in the caller's open
	// transaction, in the delete path's order.
	deleteInTx func(ctx context.Context, qtx *db.Queries, parentID string) error
	// write is the production write, run inside a transaction.
	write func(ctx context.Context, q *db.Queries, parentID string) error
	// gone is what write returns once the parent is gone: pgx.ErrNoRows for a
	// statement that returns the row it wrote, nil for one that writes nothing
	// silently.
	gone error
}

func smallAggregateWriteRaces(e *fkFreeEnv) []parentWriteRace {
	issueFor := func(t *testing.T) string { return e.fx.Issue(t, "Race issue") }
	var number atomic.Int32
	number.Store(9000)

	chatSession := func(t *testing.T) string { return e.fx.ChatSession(t, e.agentID) }
	deleteChatSession := func(ctx context.Context, qtx *db.Queries, id string) error {
		session, err := qtx.GetChatSession(ctx, parseUUID(id))
		if err != nil {
			return err
		}
		_, err = service.DeleteChatSessionRows(ctx, qtx, session)
		return err
	}

	// An agent's reply in a chat, which the agent binds its files to.
	reply := func(t *testing.T) string {
		session := chatSession(t)
		return e.fx.Insert(t, "chat_message", testutil.Cols{
			"chat_session_id": session, "role": "assistant", "content": "reply", "task_id": e.task(t, testutil.Cols{"chat_session_id": session}),
		})
	}
	deleteReplyChat := func(ctx context.Context, qtx *db.Queries, id string) error {
		message, err := qtx.GetChatMessage(ctx, parseUUID(id))
		if err != nil {
			return err
		}
		return deleteChatSession(ctx, qtx, uuidToString(message.ChatSessionID))
	}

	// A comment with nothing hanging off it, so the delete removes the row.
	comment := func(t *testing.T) string { return e.fx.Comment(t, issueFor(t), "race target") }
	deleteComment := func(ctx context.Context, qtx *db.Queries, id string) error {
		target, err := qtx.LockCommentForDelete(ctx, db.LockCommentForDeleteParams{ID: parseUUID(id), WorkspaceID: parseUUID(e.wsID)})
		if err != nil {
			return err
		}
		if _, err := qtx.CancelAgentTasksByTriggerComment(ctx, db.CancelAgentTasksByTriggerCommentParams{IssueID: target.IssueID, CommentID: target.ID}); err != nil {
			return err
		}
		ids := []pgtype.UUID{target.ID}
		if _, err := deleteCommentChildren(ctx, qtx, target.WorkspaceID, ids); err != nil {
			return err
		}
		if _, err := qtx.DeleteLeafComment(ctx, db.DeleteLeafCommentParams{ID: target.ID, WorkspaceID: target.WorkspaceID}); err != nil {
			return err
		}
		return qtx.DetachTasksFromComments(ctx, ids)
	}
	commentIssue := func(ctx context.Context, q *db.Queries, commentID string) (pgtype.UUID, error) {
		c, err := q.GetComment(ctx, parseUUID(commentID))
		return c.IssueID, err
	}

	project := func(t *testing.T) string { return e.fx.Project(t, "Race project") }
	deleteProject := func(ctx context.Context, qtx *db.Queries, id string) error {
		params := db.LockProjectForDeleteParams{ID: parseUUID(id), WorkspaceID: parseUUID(e.wsID)}
		if _, err := qtx.LockProjectForDelete(ctx, params); err != nil {
			return err
		}
		if err := qtx.DetachProjectReferences(ctx, db.DetachProjectReferencesParams{ProjectID: params.ID, WorkspaceID: params.WorkspaceID}); err != nil {
			return err
		}
		return qtx.DeleteProject(ctx, db.DeleteProjectParams{ID: params.ID, WorkspaceID: params.WorkspaceID})
	}

	skill := func(t *testing.T) string {
		return e.fx.Insert(t, "skill", testutil.Cols{"workspace_id": e.wsID, "name": "race-" + uuid.NewString()})
	}
	deleteSkill := func(ctx context.Context, qtx *db.Queries, id string) error {
		return deleteSkillRows(ctx, qtx, parseUUID(id), parseUUID(e.wsID))
	}

	return []parentWriteRace{
		{
			name: "chat message", ref: chatMessageSessionRef, parent: chatSession, deleteInTx: deleteChatSession, gone: pgx.ErrNoRows,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				_, err := q.CreateChatMessage(ctx, db.CreateChatMessageParams{ChatSessionID: parseUUID(id), Role: "user", Content: "late"})
				return err
			},
		},
		{
			name: "chat attachment", ref: attachmentSessionRef, parent: chatSession, deleteInTx: deleteChatSession, gone: pgx.ErrNoRows,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				_, err := q.CreateAttachment(ctx, db.CreateAttachmentParams{
					ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(e.wsID), UploaderType: "member", UploaderID: parseUUID(e.userID),
					Filename: "late.txt", Url: "https://files.example.test/late.txt", ContentType: "text/plain", SizeBytes: 1,
					ChatSessionID: parseUUID(id),
				})
				return err
			},
		},
		{
			// The agent binds its files to its reply without the session's lock,
			// so this is the reply's own lock against the delete's.
			name: "reply attachment", ref: attachmentMessageRef, parent: reply, deleteInTx: deleteReplyChat, gone: pgx.ErrNoRows,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				message, err := q.GetChatMessage(ctx, parseUUID(id))
				if err != nil {
					return err
				}
				if _, err := q.CreateAttachment(ctx, db.CreateAttachmentParams{
					ID: parseUUID(uuid.NewString()), WorkspaceID: parseUUID(e.wsID), UploaderType: "agent", UploaderID: parseUUID(e.agentID),
					Filename: "reply.txt", Url: "https://files.example.test/" + uuid.NewString() + ".txt", ContentType: "text/plain", SizeBytes: 1,
					TaskID: message.TaskID,
				}); err != nil {
					return err
				}
				bound, err := q.BindChatAttachmentsToMessage(ctx, db.BindChatAttachmentsToMessageParams{
					ChatMessageID: message.ID, WorkspaceID: parseUUID(e.wsID), TaskID: message.TaskID,
				})
				if err == nil && len(bound) == 0 {
					return pgx.ErrNoRows
				}
				return err
			},
		},
		{
			name: "reply", ref: commentParentRef, parent: comment, deleteInTx: deleteComment, gone: pgx.ErrNoRows,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				issueID, err := commentIssue(ctx, q, id)
				if err != nil {
					return err
				}
				_, err = q.CreateComment(ctx, db.CreateCommentParams{
					IssueID: issueID, WorkspaceID: parseUUID(e.wsID), AuthorType: "member", AuthorID: parseUUID(e.userID),
					Content: "late reply", Type: "comment", ParentID: parseUUID(id),
				})
				return err
			},
		},
		{
			// Reactions keep the explicit lock they already take (withLiveCommentLock).
			name: "reaction", ref: reactionCommentRef, parent: comment, deleteInTx: deleteComment, gone: pgx.ErrNoRows,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				if _, err := q.LockLiveComment(ctx, db.LockLiveCommentParams{ID: parseUUID(id), WorkspaceID: parseUUID(e.wsID)}); err != nil {
					return err
				}
				_, err := q.AddReaction(ctx, db.AddReactionParams{
					CommentID: parseUUID(id), WorkspaceID: parseUUID(e.wsID), ActorType: "member", ActorID: parseUUID(e.userID), Emoji: "+1",
				})
				return err
			},
		},
		{
			name: "triggered task", ref: taskTriggerCommentRef, parent: comment, deleteInTx: deleteComment, gone: pgx.ErrNoRows,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				issueID, err := commentIssue(ctx, q, id)
				if err != nil {
					return err
				}
				_, err = q.CreateAgentTask(ctx, db.CreateAgentTaskParams{
					AgentID: parseUUID(e.agentID), IssueID: issueID, TriggerCommentID: parseUUID(id), RuntimeID: parseUUID(e.runtimeID),
				})
				return err
			},
		},
		{
			name: "issue", ref: issueProjectRef, parent: project, deleteInTx: deleteProject, gone: pgx.ErrNoRows,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				_, err := q.CreateIssue(ctx, db.CreateIssueParams{
					WorkspaceID: parseUUID(e.wsID), Title: "late issue", Status: "todo", Priority: "none",
					CreatorType: "member", CreatorID: parseUUID(e.userID), Number: number.Add(1),
					ProjectID: parseUUID(id), Properties: []byte("{}"),
				})
				return err
			},
		},
		{
			name: "project resource", ref: projectResourceRef, parent: project, deleteInTx: deleteProject, gone: pgx.ErrNoRows,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				_, err := q.CreateProjectResource(ctx, db.CreateProjectResourceParams{
					ProjectID: parseUUID(id), WorkspaceID: parseUUID(e.wsID), ResourceType: "github_repo",
					ResourceRef: []byte(`{"url":"https://github.com/example/late"}`),
				})
				return err
			},
		},
		{
			name: "agent skill", ref: agentSkillRef, parent: skill, deleteInTx: deleteSkill, gone: nil,
			write: func(ctx context.Context, q *db.Queries, id string) error {
				return q.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: parseUUID(e.agentID), SkillID: parseUUID(id)})
			},
		},
	}
}

func (e *fkFreeEnv) inTx(t *testing.T, ctx context.Context, fn func(*db.Queries) error) error {
	t.Helper()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(e.h.Queries.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func backendPID(t *testing.T, ctx context.Context, tx pgx.Tx) int32 {
	t.Helper()
	var pid int32
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

// A child write that arrives while its parent is being deleted waits for the
// delete, then writes nothing, instead of leaving a row that names the deleted
// parent. No foreign key backs this up: the database has none.
func TestSmallAggregateWrites_WaitForParentDeleteAndWriteNothing(t *testing.T) {
	e := newFKFreeEnv(t)
	for _, race := range smallAggregateWriteRaces(e) {
		t.Run(race.name, func(t *testing.T) {
			ctx := context.Background()
			// The write works on a live parent, so what it returns below comes
			// from the delete and nothing else.
			if err := e.inTx(t, ctx, func(q *db.Queries) error { return race.write(ctx, q, race.parent(t)) }); err != nil {
				t.Fatalf("write to a live parent: %v", err)
			}

			parentID := race.parent(t)
			tx, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			deletePID := backendPID(t, ctx, tx)
			if err := race.deleteInTx(ctx, e.h.Queries.WithTx(tx), parentID); err != nil {
				t.Fatalf("delete: %v", err)
			}
			done := make(chan error, 1)
			go func() {
				done <- e.inTx(t, ctx, func(q *db.Queries) error { return race.write(ctx, q, parentID) })
			}()
			waitForBackendBlockedBy(t, ctx, deletePID)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			writeErr := <-done

			var pgErr *pgconn.PgError
			if errors.As(writeErr, &pgErr) && pgErr.Code == "23503" {
				t.Fatalf("a foreign key refused the write (%v); the parent lock must hold on its own", writeErr)
			}
			if !errors.Is(writeErr, race.gone) && writeErr != race.gone {
				t.Fatalf("write after the parent was deleted: err = %v, want %v", writeErr, race.gone)
			}
			if n := e.fx.References(t, race.ref, parentID); n != 0 {
				t.Errorf("%d rows of %s name the deleted parent", n, race.ref)
			}
		})
	}
}

// A write that locked the parent first holds the delete until it commits; the
// delete's cleanup then sees the new row and removes or detaches it.
func TestSmallAggregateDeletes_WaitForChildWriteAndCleanItUp(t *testing.T) {
	e := newFKFreeEnv(t)
	for _, race := range smallAggregateWriteRaces(e) {
		if race.ref == commentParentRef {
			// A reply that lands first makes the delete keep its parent as a
			// tombstone; the comment test covers that.
			continue
		}
		t.Run(race.name, func(t *testing.T) {
			ctx := context.Background()
			parentID := race.parent(t)
			wtx, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer wtx.Rollback(ctx)
			writerPID := backendPID(t, ctx, wtx)
			if err := race.write(ctx, e.h.Queries.WithTx(wtx), parentID); err != nil {
				t.Fatalf("write: %v", err)
			}
			done := make(chan error, 1)
			go func() {
				done <- e.inTx(t, ctx, func(q *db.Queries) error { return race.deleteInTx(ctx, q, parentID) })
			}()
			waitForBackendBlockedBy(t, ctx, writerPID)
			if err := wtx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatalf("delete: %v", err)
			}
			if n := e.fx.References(t, race.ref, parentID); n != 0 {
				t.Errorf("%d rows of %s name the deleted parent", n, race.ref)
			}
		})
	}
}

// An edit that leaves project_id alone loaded it before the project was
// deleted, so it must not write it back: deleting the project clears the
// autopilot's project_id without touching updated_at, and no foreign key
// refuses the stale id any more (MUL-11572).
func TestUpdateAutopilot_ProjectDeletedDuringEditKeepsItCleared(t *testing.T) {
	e := newFKFreeEnv(t)
	ctx := context.Background()
	projectID := e.fx.Project(t, "Deleted mid-edit")
	autopilotID := e.fx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": e.wsID, "title": "Nightly", "assignee_id": e.agentID,
		"created_by_type": "member", "created_by_id": e.userID, "project_id": projectID,
	})

	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	deletePID := backendPID(t, ctx, tx)
	qtx := e.h.Queries.WithTx(tx)
	project := db.LockProjectForDeleteParams{ID: parseUUID(projectID), WorkspaceID: parseUUID(e.wsID)}
	if _, err := qtx.LockProjectForDelete(ctx, project); err != nil {
		t.Fatal(err)
	}
	if err := qtx.DetachProjectReferences(ctx, db.DetachProjectReferencesParams{ProjectID: project.ID, WorkspaceID: project.WorkspaceID}); err != nil {
		t.Fatal(err)
	}
	if err := qtx.DeleteProject(ctx, db.DeleteProjectParams{ID: project.ID, WorkspaceID: project.WorkspaceID}); err != nil {
		t.Fatal(err)
	}

	// The edit reads the autopilot, project included, before the delete
	// commits, then waits for the row the delete holds.
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		e.h.UpdateAutopilot(w, e.requestWithBody(http.MethodPatch, "/api/autopilots/"+autopilotID,
			strings.NewReader(`{"title":"Nightly, renamed"}`), "id", autopilotID))
		done <- w
	}()
	waitForBackendBlockedBy(t, ctx, deletePID)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	w := <-done

	if w.Code != http.StatusConflict {
		t.Errorf("UpdateAutopilot = %d %s, want 409 asking for a reload", w.Code, w.Body.String())
	}
	if n := e.fx.References(t, autopilotProjectRef, projectID); n != 0 {
		t.Error("the edit wrote the deleted project back onto the autopilot")
	}
}

// chatDeletingStorage deletes the chat an upload is for while the object is
// being stored, which is the window the upload handler's deleted-chat case is
// for.
type chatDeletingStorage struct {
	flakyObjectStorage
	whileUploading func()
}

func (s *chatDeletingStorage) Upload(ctx context.Context, key string, data []byte, contentType, filename string) (string, error) {
	s.whileUploading()
	return s.flakyObjectStorage.Upload(ctx, key, data, contentType, filename)
}

func (s *chatDeletingStorage) UploadStream(ctx context.Context, key string, reader io.Reader, size int64, contentType, filename string) (string, error) {
	s.whileUploading()
	return s.flakyObjectStorage.UploadStream(ctx, key, reader, size, contentType, filename)
}

// An upload into a chat deleted while the file was stored writes no attachment
// row and deletes the stored object. With no foreign key there is no 23503 to
// recognise the case by; the insert finds no session to lock instead.
func TestUploadFile_ChatDeletedDuringUploadWritesNoRow(t *testing.T) {
	e := newFKFreeEnv(t)
	sessionID := e.fx.ChatSession(t, e.agentID, testutil.Cols{"explicitly_created_at": testutil.Raw("now()")})
	uploads := 0
	store := &chatDeletingStorage{whileUploading: func() {
		uploads++
		w := httptest.NewRecorder()
		e.h.DeleteChatSession(w, e.request(http.MethodDelete, "/api/chat/sessions/"+sessionID, "sessionId", sessionID))
		if w.Code != http.StatusNoContent {
			t.Errorf("DeleteChatSession: %d %s", w.Code, w.Body.String())
		}
	}}
	e.h.Storage = store

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "late.png")
	if err != nil {
		t.Fatal(err)
	}
	part.Write([]byte("\x89PNG\r\n\x1a\nrest-of-bytes"))
	if err := form.WriteField("chat_session_id", sessionID); err != nil {
		t.Fatal(err)
	}
	form.Close()
	req := e.request(http.MethodPost, "/api/upload-file")
	req.Body = io.NopCloser(&body)
	req.ContentLength = int64(body.Len())
	req.Header.Set("Content-Type", form.FormDataContentType())

	w := httptest.NewRecorder()
	e.h.UploadFile(w, req)
	if uploads != 1 {
		t.Fatalf("the upload was refused before the object was stored (%d %s); the race was not set up", w.Code, w.Body.String())
	}
	if w.Code != http.StatusNotFound {
		t.Fatalf("upload into a chat deleted meanwhile: %d %s, want 404", w.Code, w.Body.String())
	}
	if n := e.fx.References(t, attachmentSessionRef, sessionID); n != 0 {
		t.Errorf("%d attachments name the deleted chat", n)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.deleted) == 0 {
		t.Error("the uploaded object was left in storage with nothing pointing at it")
	}
}
