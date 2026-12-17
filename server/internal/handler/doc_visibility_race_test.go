package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A write that checked access before a concurrent
// reclaim must not land on the now-private item, and its event must use the
// visibility the write actually ran under.
//
// The reclaim is held open in a test transaction that takes the same locks,
// in the same order, as MoveDoc / MoveDocFolder (doc tree advisory lock, then
// the row UPDATE through the production sqlc queries). The write under test
// goes through its real handler; the test only controls when the reclaim
// commits. The reclaim handlers themselves are covered by
// TestPrivateDocIsolationAndFolderInheritance.
func TestDocWritesSerializeWithReclaim(t *testing.T) {
	ctx := context.Background()
	ws := dbfx.Workspace(t, "doc reclaim race", "doc-race-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-race-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-race-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")
	wsUUID := parseUUID(ws)
	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		return r
	}

	var docEvents []events.Event
	var mu sync.Mutex
	testHandler.Bus.Subscribe(protocol.EventDocCommentChanged, func(e events.Event) {
		if e.WorkspaceID == ws {
			mu.Lock()
			docEvents = append(docEvents, e)
			mu.Unlock()
		}
	})

	newDoc := func(t *testing.T) DocResponse {
		var doc DocResponse
		testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
			"title": "shared", "content": "anchor text",
		})).Want(http.StatusCreated).JSON(&doc)
		return doc
	}
	// holdReclaim makes the doc private to alice in an open transaction and
	// returns its commit function.
	holdReclaim := func(t *testing.T, docID string) func() {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		q := testHandler.Queries.WithTx(tx)
		if err := q.LockDocTree(ctx, wsUUID); err != nil {
			t.Fatal(err)
		}
		if _, err := q.MoveDoc(ctx, db.MoveDocParams{ID: parseUUID(docID), WorkspaceID: wsUUID, Visibility: docVisibilityPrivate, OwnerID: parseUUID(alice)}); err != nil {
			t.Fatal(err)
		}
		done := false
		t.Cleanup(func() {
			if !done {
				tx.Rollback(ctx)
			}
		})
		return func() {
			done = true
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	// runBlocked starts the handler, checks that it waits for the reclaim,
	// then commits the reclaim and returns the handler's status.
	runBlocked := func(t *testing.T, commit func(), call func() int) int {
		result := make(chan int, 1)
		go func() { result <- call() }()
		select {
		case code := <-result:
			t.Fatalf("write finished with %d while the reclaim held its locks", code)
		case <-time.After(300 * time.Millisecond):
		}
		commit()
		select {
		case code := <-result:
			return code
		case <-time.After(10 * time.Second):
			t.Fatal("write did not finish after the reclaim committed")
		}
		return 0
	}
	call := func(h http.HandlerFunc, req *http.Request) func() int {
		return func() int {
			rec := httptest.NewRecorder()
			h(rec, req)
			return rec.Code
		}
	}

	t.Run("former viewer cannot start a discussion", func(t *testing.T) {
		doc := newDoc(t)
		commit := holdReclaim(t, doc.ID)
		req := withURLParam(reqAs(bob, "POST", "/api/docs/"+doc.ID+"/comments", map[string]any{
			"content": "late", "anchor_quote": "anchor",
		}), "id", doc.ID)
		if code := runBlocked(t, commit, call(testHandler.CreateDocComment, req)); code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", code)
		}
		if n := dbfx.Count(t, "SELECT count(*) FROM doc_comment WHERE doc_id=$1", doc.ID); n != 0 {
			t.Fatalf("doc_comment rows = %d after reclaim, want 0", n)
		}
	})

	t.Run("former viewer cannot reply, resolve or delete", func(t *testing.T) {
		doc := newDoc(t)
		var root DocCommentResponse
		testutil.Call(t, testHandler.CreateDocComment, withURLParam(reqAs(bob, "POST", "/api/docs/"+doc.ID+"/comments", map[string]any{
			"content": "early", "anchor_quote": "anchor",
		}), "id", doc.ID)).Want(http.StatusCreated).JSON(&root)

		for _, op := range []struct {
			name string
			h    http.HandlerFunc
			req  func() *http.Request
		}{
			{"reply", testHandler.CreateDocComment, func() *http.Request {
				return withURLParam(reqAs(bob, "POST", "/api/docs/"+doc.ID+"/comments", map[string]any{"content": "late", "parent_id": root.ID}), "id", doc.ID)
			}},
			{"resolve", testHandler.ResolveDocComment, func() *http.Request {
				return withURLParams(reqAs(bob, "POST", "/api/docs/"+doc.ID+"/comments/"+root.ID+"/resolve", nil), "id", doc.ID, "docCommentId", root.ID)
			}},
			{"delete", testHandler.DeleteDocComment, func() *http.Request {
				return withURLParams(reqAs(bob, "DELETE", "/api/docs/"+doc.ID+"/comments/"+root.ID, nil), "id", doc.ID, "docCommentId", root.ID)
			}},
		} {
			t.Run(op.name, func(t *testing.T) {
				dbfx.Exec(t, "UPDATE doc SET visibility='workspace', owner_id=NULL WHERE id=$1", doc.ID)
				commit := holdReclaim(t, doc.ID)
				if code := runBlocked(t, commit, call(op.h, op.req())); code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404", code)
				}
			})
		}
		if n := dbfx.Count(t, "SELECT count(*) FROM doc_comment WHERE doc_id=$1 AND resolved_at IS NULL", doc.ID); n != 1 {
			t.Fatalf("doc_comment rows = %d, want only the unresolved root", n)
		}
	})

	t.Run("owner's comment event follows the committed visibility", func(t *testing.T) {
		doc := newDoc(t)
		mu.Lock()
		docEvents = nil
		mu.Unlock()
		commit := holdReclaim(t, doc.ID)
		req := withURLParam(reqAs(alice, "POST", "/api/docs/"+doc.ID+"/comments", map[string]any{
			"content": "mine", "anchor_quote": "anchor",
		}), "id", doc.ID)
		if code := runBlocked(t, commit, call(testHandler.CreateDocComment, req)); code != http.StatusCreated {
			t.Fatalf("status = %d, want 201", code)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(docEvents) != 1 || docEvents[0].MemberPrivateUserID != alice {
			t.Fatalf("comment events = %+v, want one routed privately to the owner", docEvents)
		}
	})

	// The other order: a write holding the doc row (as lockDocForWrite does)
	// makes a reclaim wait for it, so the write commits under the visibility
	// it checked and its event, sent after commit, matches the doc it wrote to.
	// The reclaim then applies and cancels runs as usual.
	t.Run("reclaim waits for a write that holds the doc", func(t *testing.T) {
		doc := newDoc(t)
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := testHandler.Queries.WithTx(tx).GetDocForUpdate(ctx, db.GetDocForUpdateParams{ID: parseUUID(doc.ID), WorkspaceID: wsUUID}); err != nil {
			t.Fatal(err)
		}
		commit := func() {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		req := withURLParam(reqAs(alice, "POST", "/api/docs/"+doc.ID+"/move", map[string]any{
			"folder_id": nil, "visibility": docVisibilityPrivate,
		}), "id", doc.ID)
		if code := runBlocked(t, commit, call(testHandler.MoveDoc, req)); code != http.StatusOK {
			t.Fatalf("reclaim status = %d, want 200", code)
		}
	})

	t.Run("folder reclaim waits for a rename holding the doc tree", func(t *testing.T) {
		var folder DocFolderResponse
		testutil.Call(t, testHandler.CreateDocFolder, reqAs(alice, "POST", "/api/doc-folders", map[string]any{"title": "Shared"})).
			Want(http.StatusCreated).JSON(&folder)
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := testHandler.Queries.WithTx(tx).LockDocTree(ctx, wsUUID); err != nil {
			t.Fatal(err)
		}
		commit := func() {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		req := withURLParam(reqAs(alice, "POST", "/api/doc-folders/"+folder.ID+"/move", map[string]any{
			"parent_id": nil, "visibility": docVisibilityPrivate,
		}), "id", folder.ID)
		if code := runBlocked(t, commit, call(testHandler.MoveDocFolder, req)); code != http.StatusOK {
			t.Fatalf("folder reclaim status = %d, want 200", code)
		}
	})

	t.Run("former viewer cannot rename a reclaimed folder", func(t *testing.T) {
		var folder DocFolderResponse
		testutil.Call(t, testHandler.CreateDocFolder, reqAs(alice, "POST", "/api/doc-folders", map[string]any{"title": "Shared"})).
			Want(http.StatusCreated).JSON(&folder)
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		q := testHandler.Queries.WithTx(tx)
		if err := q.LockDocTree(ctx, wsUUID); err != nil {
			t.Fatal(err)
		}
		if _, err := q.MoveDocFolder(ctx, db.MoveDocFolderParams{ID: parseUUID(folder.ID), WorkspaceID: wsUUID, Visibility: docVisibilityPrivate, OwnerID: parseUUID(alice)}); err != nil {
			t.Fatal(err)
		}
		commit := func() {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		req := withURLParam(reqAs(bob, "PATCH", "/api/doc-folders/"+folder.ID, map[string]any{"title": "Renamed by Bob"}), "id", folder.ID)
		if code := runBlocked(t, commit, call(testHandler.UpdateDocFolder, req)); code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", code)
		}
		if n := dbfx.Count(t, "SELECT count(*) FROM doc_folder WHERE id=$1 AND title='Shared'", folder.ID); n != 1 {
			t.Fatal("folder was renamed after it became private")
		}
	})
}

// A discussion write holds the doc row lock in its
// transaction, so it must not need a second pool connection meanwhile. With a
// one-connection pool, any pool read under the lock would wait for itself;
// the agent reply (which reads its run) and the member resolve/delete paths
// all have to finish.
func TestDocDiscussionWritesFitOneConnection(t *testing.T) {
	cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip("DATABASE_URL required")
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	one := New(db.New(pool), pool, testHandler.Hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, Config{})

	doc := createDocForTest(t)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), "DELETE FROM agent_task_queue WHERE doc_id = $1", doc.ID)
		testPool.Exec(context.Background(), "DELETE FROM doc_comment WHERE doc_id = $1", doc.ID)
	})
	agentID := createHandlerTestAgent(t, fmt.Sprintf("One Conn %d", time.Now().UnixNano()), nil)
	var asked DocCommentResponse
	testutil.Call(t, testHandler.CreateDocComment, withURLParam(newRequest("POST", "/comments", map[string]any{
		"content": "Fix this [@A](mention://agent/" + agentID + ")", "anchor_quote": "Original",
	}), "id", doc.ID)).Want(http.StatusCreated).JSON(&asked)
	tasks := docTasksFor(t, doc.ID)
	if len(tasks) != 1 {
		t.Fatalf("want one run, have %+v", tasks)
	}

	call := func(h http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
		defer cancel()
		rec := httptest.NewRecorder()
		h(rec, req.WithContext(ctx))
		return rec
	}
	req := withURLParam(newRequest("POST", "/comments", map[string]any{"content": "From the run", "parent_id": asked.ID}), "id", doc.ID)
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", agentID)
	req.Header.Set("X-Task-ID", tasks[0].ID)
	if rec := call(one.CreateDocComment, req); rec.Code != http.StatusCreated {
		t.Fatalf("agent reply on a one-connection pool: %d %s", rec.Code, rec.Body.String())
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM doc_comment WHERE parent_id=$1 AND author_type='agent' AND source_task_id=$2", asked.ID, tasks[0].ID); n != 1 {
		t.Fatalf("agent replies with source task = %d, want 1", n)
	}
	if rec := call(one.ResolveDocComment, withURLParams(newRequest("POST", "/resolve", nil), "id", doc.ID, "docCommentId", asked.ID)); rec.Code != http.StatusOK {
		t.Fatalf("resolve on a one-connection pool: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(one.DeleteDocComment, withURLParams(newRequest("DELETE", "/c", nil), "id", doc.ID, "docCommentId", asked.ID)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete on a one-connection pool: %d %s", rec.Code, rec.Body.String())
	}
}

// A run that finishes without replying gets its output posted into its
// discussion (ensureDocReply). That reply must follow the same rule as a
// reply the run writes itself: once the doc is private, only a run its owner
// started on an agent nobody else owns may post there.
func TestDocFallbackReplySerializesWithReclaim(t *testing.T) {
	ctx := context.Background()
	ws := dbfx.Workspace(t, "doc fallback reclaim", "doc-fallback-race-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-fallback-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-fallback-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")
	wsUUID := parseUUID(ws)
	aliceRT := dbfx.Runtime(t, "alice-fallback-rt", testutil.Cols{"workspace_id": ws, "owner_id": alice, "status": "online"})
	bobRT := dbfx.Runtime(t, "bob-fallback-rt", testutil.Cols{"workspace_id": ws, "owner_id": bob, "status": "online"})
	aliceAgent := dbfx.Agent(t, "Alice Fallback Bot", aliceRT, testutil.Cols{"workspace_id": ws, "owner_id": alice})
	bobAgent := dbfx.Agent(t, "Bob Fallback Bot", bobRT, testutil.Cols{"workspace_id": ws, "owner_id": bob})

	var docEvents []events.Event
	var mu sync.Mutex
	testHandler.Bus.Subscribe(protocol.EventDocCommentChanged, func(e events.Event) {
		if e.WorkspaceID == ws {
			mu.Lock()
			docEvents = append(docEvents, e)
			mu.Unlock()
		}
	})

	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		return r
	}
	ctxJSON := fmt.Sprintf(`{"type":"doc_comment","workspace_id":%q}`, ws)
	// setup creates a workspace doc by alice with a discussion and a running
	// task on it, originated by originator on agent.
	setup := func(t *testing.T, originator, agent, runtime string) (docID, rootID, taskID string) {
		var doc DocResponse
		testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{
			"title": "shared", "content": "anchor text",
		})).Want(http.StatusCreated).JSON(&doc)
		rootID = dbfx.Insert(t, "doc_comment", testutil.Cols{
			"doc_id": doc.ID, "workspace_id": ws, "author_type": "member", "author_id": originator, "content": "Summarize this",
		})
		taskID = dbfx.Insert(t, "agent_task_queue", testutil.Cols{
			"agent_id": agent, "runtime_id": runtime, "doc_id": doc.ID, "doc_thread_id": rootID, "doc_comment_id": rootID,
			"status": "running", "priority": 1, "originator_user_id": originator, "accountable_user_id": originator,
			"originator_source": "human", "context": ctxJSON, "started_at": time.Now(), "dispatched_at": time.Now(),
		})
		return doc.ID, rootID, taskID
	}
	holdReclaim := func(t *testing.T, docID string) func() {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		q := testHandler.Queries.WithTx(tx)
		if err := q.LockDocTree(ctx, wsUUID); err != nil {
			t.Fatal(err)
		}
		if _, err := q.MoveDoc(ctx, db.MoveDocParams{ID: parseUUID(docID), WorkspaceID: wsUUID, Visibility: docVisibilityPrivate, OwnerID: parseUUID(alice)}); err != nil {
			t.Fatal(err)
		}
		done := false
		t.Cleanup(func() {
			if !done {
				tx.Rollback(ctx)
			}
		})
		return func() {
			done = true
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	// completeBlocked completes the task while the reclaim holds its locks,
	// checks that the fallback reply waits for it, then commits the reclaim.
	completeBlocked := func(t *testing.T, taskID string, commit func()) {
		done := make(chan error, 1)
		go func() {
			_, err := testHandler.TaskService.CompleteTask(context.Background(), parseUUID(taskID),
				[]byte(`{"output":"The section says we ship Friday."}`), "", "", "", false, "", "")
			done <- err
		}()
		select {
		case err := <-done:
			t.Fatalf("completion finished (err=%v) while the reclaim held the doc", err)
		case <-time.After(300 * time.Millisecond):
		}
		commit()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("CompleteTask: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("completion did not finish after the reclaim committed")
		}
	}
	replies := func(rootID, taskID string) int {
		return dbfx.Count(t, "SELECT count(*) FROM doc_comment WHERE parent_id = $1 AND source_task_id = $2", rootID, taskID)
	}

	t.Run("another member's run does not post on the reclaimed doc", func(t *testing.T) {
		docID, rootID, taskID := setup(t, bob, bobAgent, bobRT)
		mu.Lock()
		docEvents = nil
		mu.Unlock()
		completeBlocked(t, taskID, holdReclaim(t, docID))
		if n := replies(rootID, taskID); n != 0 {
			t.Fatalf("fallback replies = %d on a doc reclaimed before the reply, want 0", n)
		}
		if n := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE details->>'thread_id' = $1", rootID); n != 0 {
			t.Fatalf("notifications = %d for a reply that was not posted, want 0", n)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(docEvents) != 0 {
			t.Fatalf("comment events = %+v, want none", docEvents)
		}
	})

	t.Run("the owner's own run still posts, routed privately", func(t *testing.T) {
		docID, rootID, taskID := setup(t, alice, aliceAgent, aliceRT)
		mu.Lock()
		docEvents = nil
		mu.Unlock()
		completeBlocked(t, taskID, holdReclaim(t, docID))
		if n := replies(rootID, taskID); n != 1 {
			t.Fatalf("fallback replies = %d, want 1", n)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(docEvents) != 1 || docEvents[0].MemberPrivateUserID != alice {
			t.Fatalf("comment events = %+v, want one routed privately to the owner", docEvents)
		}
	})
}
