package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

const nativeSteerText = "  keep the original spacing\n补充条件  "

type nativeSteerFixture struct {
	session, active, queued, message, text string
	attachments                            []string
	wantContent                            []map[string]any
	targets, posts                         atomic.Int32
	echoVisible                            atomic.Bool
	nativeStatus                           atomic.Value
	activeTurn                             atomic.Value
}

func newNativeSteerFixture(t *testing.T, sendViaComposer bool, postCode int, onPost func()) *nativeSteerFixture {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	runtimeID := dbfx.Runtime(t, "Native steer runtime", testutil.Cols{"provider": "agents_api"})
	agentID := dbfx.Agent(t, "Native steer agent", runtimeID)
	f := &nativeSteerFixture{session: createHandlerTestChatSession(t, agentID), text: nativeSteerText,
		wantContent: []map[string]any{{"type": "text", "text": nativeSteerText}}}
	// A stale chat pointer must never override the pinned running task's Session.
	dbfx.Exec(t, `UPDATE chat_session SET session_id='sess_previous' WHERE id=$1`, f.session)
	f.active = dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "chat_session_id": f.session, "status": "running", "session_id": "sess_active",
	})
	dbfx.Insert(t, "chat_message", testutil.Cols{
		"chat_session_id": f.session, "role": "user", "content": "original request", "task_id": f.active,
	})
	if !sendViaComposer {
		f.queued = dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": f.session})
		dbfx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1`, f.queued)
		f.message = dbfx.Insert(t, "chat_message", testutil.Cols{
			"chat_session_id": f.session, "role": "user", "content": f.text, "task_id": f.queued,
		})
	}

	f.activeTurn.Store("turn_active")
	f.nativeStatus.Store("")
	echo := func() map[string]any {
		return map[string]any{"id": "evt_input", "type": "user.message", "mode": "steer", "session_thread_id": "primary",
			"expected_turn_id": "turn_active", "metadata": map[string]string{"multica_chat_message_id": f.message},
			"content": f.wantContent}
	}
	const sessionPath = "/v1/agents-api/sessions/sess_active"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer steer-test" {
			t.Error("wrong fixture connection")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + sessionPath:
			fmt.Fprint(w, `{"id":"sess_active","environment_id":"env_test"}`)
		case "GET /v1/agents-api/environments/env_test":
			fmt.Fprint(w, `{"id":"env_test","config":{"type":"cloud"}}`)
		case "GET " + sessionPath + "/threads":
			f.targets.Add(1)
			fmt.Fprintf(w, `{"data":[{"id":"primary","session_id":"sess_active","parent_thread_id":null,"active_turn_id":%q}]}`, f.activeTurn.Load())
		case "POST " + sessionPath + "/events":
			attempt := f.posts.Add(1)
			var body struct {
				Events []struct {
					Type, Mode string
					Thread     string `json:"session_thread_id"`
					Turn       string `json:"expected_turn_id"`
					Metadata   map[string]string
					Content    []map[string]any
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Events) != 1 {
				t.Errorf("invalid steer batch: %+v, %v", body, err)
				http.Error(w, "invalid fixture request", http.StatusBadRequest)
				return
			}
			e := body.Events[0]
			if e.Type != "user.message" || e.Mode != "steer" || e.Thread != "primary" || e.Turn != "turn_active" ||
				e.Metadata["multica_chat_message_id"] != f.message || r.Header.Get("Idempotency-Key") != "multica:steer:"+f.message ||
				!reflect.DeepEqual(e.Content, f.wantContent) {
				t.Errorf("steer lost its target, original input, or request identity: %+v", e)
			}
			if onPost != nil && attempt == 1 {
				onPost()
			}
			w.WriteHeader(postCode)
			switch postCode {
			case http.StatusOK:
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{echo()}})
			case http.StatusConflict:
				fmt.Fprint(w, `{"error":{"details":{"error_code":"steer_target_unavailable"}}}`)
			}
		case "GET " + sessionPath + "/events":
			data := []any{}
			switch r.URL.Query().Get("types[]") {
			case "user.message":
				if f.echoVisible.Load() {
					data = append(data, echo())
				}
			case "session.input_status":
				// A receipt for another turn cannot advance this message.
				data = append(data, map[string]string{"type": "session.input_status", "mode": "steer",
					"input_event_id": "evt_input", "expected_turn_id": "other_turn", "status": "applied"})
				if state := f.nativeStatus.Load().(string); state != "" {
					data = append(data, map[string]string{"type": "session.input_status", "mode": "steer",
						"input_event_id": "evt_input", "expected_turn_id": "turn_active", "status": state})
				}
			default:
				t.Errorf("unexpected recovery query %s", r.URL.RequestURI())
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "has_more": false})
		default:
			t.Errorf("unexpected remote request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(remotemcp.DevOriginsEnv, server.URL)
	t.Setenv(remotemcp.DevCAEnv, ca)
	cfg, err := json.Marshal(managedCloudSettings{BaseURL: server.URL, Token: "steer-test"})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := testHandler.sealVCSSecret(string(cfg))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.InsertNoID(t, "cloud_agent_connection", testutil.Cols{
		"workspace_id": testWorkspaceID, "provider": "agents_api", "owner_id": testUserID,
		"token_id": testUserID, "config_encrypted": sealed,
	}, "workspace_id=$1 AND provider='agents_api'", testWorkspaceID)
	return f
}

func (f *nativeSteerFixture) request(t *testing.T, taskID, expected string) *http.Request {
	t.Helper()
	req := newRequestAs(testUserID, http.MethodPost, "/api/chat/sessions/"+f.session+"/queued-tasks/"+taskID+"/prioritize",
		map[string]string{"expected_active_task_id": expected})
	return chatPendingCtxAs(t, withURLParams(req, "sessionId", f.session, "taskId", taskID), testUserID)
}

func (f *nativeSteerFixture) prioritize(t *testing.T, expected, want string) {
	t.Helper()
	f.prioritizeTask(t, f.queued, expected, want)
}

func (f *nativeSteerFixture) prioritizeTask(t *testing.T, taskID, expected, want string) {
	t.Helper()
	req := f.request(t, taskID, expected)
	ctx, cancel := context.WithTimeout(req.Context(), 10*time.Second)
	defer cancel()
	resp := testutil.Decode[PrioritizeQueuedChatTaskResponse](t, testHandler.PrioritizeQueuedChatTask, req.WithContext(ctx), http.StatusOK)
	if resp.TaskID != taskID || resp.SteerStatus != want {
		t.Fatalf("prioritize = %+v, want queued task %s with %s", resp, taskID, want)
	}
}

func (f *nativeSteerFixture) transcript(t *testing.T, page bool, want string) {
	t.Helper()
	path := "/api/chat/sessions/" + f.session + "/messages"
	if page {
		path += "/page"
	}
	req := chatPendingCtxAs(t, withURLParam(newRequestAs(testUserID, http.MethodGet, path, nil), "sessionId", f.session), testUserID)
	var messages []ChatMessageResponse
	if page {
		var resp ChatMessagesPageResponse
		testutil.Call(t, testHandler.ListChatMessagesPage, req).Want(http.StatusOK).JSON(&resp)
		messages = resp.Messages
	} else {
		testutil.Call(t, testHandler.ListChatMessages, req).Want(http.StatusOK).JSON(&messages)
	}
	if len(messages) != 2 {
		t.Fatalf("expected original request and one steer, got %+v", messages)
	}
	var found, original bool
	for _, m := range messages {
		if m.ID == f.message {
			found = m.Role == "user" && m.TaskID != nil && *m.TaskID == f.queued && m.Content == f.text && m.SteerStatus == want
			var ids []string
			for _, a := range m.Attachments {
				ids = append(ids, a.ID)
			}
			if !slices.Equal(ids, f.attachments) {
				t.Fatalf("transcript attachments=%v want %v", ids, f.attachments)
			}
		} else {
			original = m.TaskID != nil && *m.TaskID == f.active && m.Content == "original request" && m.SteerStatus == ""
		}
	}
	if !found || !original {
		t.Fatalf("expected original message and %s steer in transcript: %+v", want, messages)
	}
}

func (f *nativeSteerFixture) checkTasks(t *testing.T, wantPosts, wantTargets int32) {
	t.Helper()
	var active, queued string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1 AND session_id='sess_active'`, f.active).Scan(&active)
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, f.queued).Scan(&queued)
	n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1`, f.session)
	if active != "running" || queued != "cancelled" || n != 2 || f.posts.Load() != wantPosts || f.targets.Load() != wantTargets {
		t.Fatalf("active=%s queued=%s tasks=%d target reads=%d posts=%d", active, queued, n, f.targets.Load(), f.posts.Load())
	}
}

func TestChatNativeSteerIncludesQuotedMessage(t *testing.T) {
	f := newNativeSteerFixture(t, false, http.StatusOK, nil)
	var originalID string
	dbfx.QueryRow(t, "SELECT id FROM chat_message WHERE task_id=$1", f.active).Scan(&originalID)
	dbfx.Exec(t, "UPDATE chat_message SET quoted_message_id=$1 WHERE id=$2", originalID, f.message)
	original, err := testHandler.Queries.GetChatMessage(t.Context(), parseUUID(originalID))
	if err != nil {
		t.Fatal(err)
	}
	f.wantContent[0]["text"] = renderChatQuote(original, nil, nil) + "\n\n" + f.text
	f.prioritize(t, f.active, "submitted")
	f.transcript(t, true, "submitted")
	f.checkTasks(t, 1, 1)
}

func TestChatNativeSteerDuplicateAndTranscript(t *testing.T) {
	posted, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	f := newNativeSteerFixture(t, false, http.StatusOK, func() {
		close(posted)
		<-release
	})
	req := f.request(t, f.queued, f.active)
	ctx, cancel := context.WithTimeout(req.Context(), 30*time.Second)
	done := make(chan *httptest.ResponseRecorder, 1)
	finished := make(chan struct{})
	defer func() {
		unblock()
		cancel()
		<-finished
	}()
	go func() {
		defer close(finished)
		w := httptest.NewRecorder()
		testHandler.PrioritizeQueuedChatTask(w, req.WithContext(ctx))
		done <- w
	}()
	select {
	case <-posted:
	case w := <-done:
		t.Fatalf("handler returned before the POST: %d %s", w.Code, w.Body)
	case <-time.After(10 * time.Second):
		t.Fatal("handler never reached the upstream POST")
	}
	f.prioritize(t, f.active, "unknown")
	unblock()
	var resp PrioritizeQueuedChatTaskResponse
	select {
	case w := <-done:
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.TaskID != f.queued || resp.SteerStatus != "submitted" {
			t.Fatalf("persisted POST echo: %d %s", w.Code, w.Body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("steer handler did not return after the POST")
	}
	f.transcript(t, true, "submitted")
	f.nativeStatus.Store("accepted")
	f.transcript(t, false, "accepted")
	f.nativeStatus.Store("applied")
	f.transcript(t, true, "applied")
	f.prioritize(t, f.active, "applied")
	f.checkTasks(t, 1, 1)
}

func TestChatNativeSteerSurvivesReloadDuringStartup(t *testing.T) {
	f := newNativeSteerFixture(t, false, http.StatusOK, nil)
	f.activeTurn.Store("")
	req := f.request(t, f.queued, f.active)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		testHandler.PrioritizeQueuedChatTask(w, req.WithContext(ctx))
		done <- w
	}()
	deadline := time.After(5 * time.Second)
	for f.targets.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("startup did not reach target lookup")
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Reload disconnects the first browser. A duplicate click on another
	// client reads the same reservation without starting another POST.
	cancel()
	f.prioritize(t, f.active, "waiting")
	f.transcript(t, true, "waiting")
	f.activeTurn.Store("turn_active")
	select {
	case w := <-done:
		if w.Code != 200 || !strings.Contains(w.Body.String(), "submitted") {
			t.Fatalf("steer after disconnect: %d %s", w.Code, w.Body)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("steer never reached the original turn")
	}
	f.transcript(t, false, "submitted")
	if f.posts.Load() != 1 {
		t.Fatalf("got %d upstream submissions", f.posts.Load())
	}
}

func TestChatNativeSteerKeepsOriginalInputBeforeEarlySupplement(t *testing.T) {
	f := newNativeSteerFixture(t, false, http.StatusOK, nil)
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='queued',session_id=NULL WHERE id=$1`, f.active)
	req := f.request(t, f.queued, f.active)
	done := make(chan struct{})
	go func() {
		defer close(done)
		testHandler.PrioritizeQueuedChatTask(httptest.NewRecorder(), req)
	}()
	defer func() {
		dbfx.Exec(t, `UPDATE agent_task_queue SET status='running',session_id='sess_active' WHERE id=$1`, f.active)
		<-done
	}()
	deadline := time.Now().Add(4 * time.Second)
	for dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND result->>'status'='waiting'`, f.queued) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("steer was not reserved before dispatch")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := testHandler.Queries.ReanchorClaimedDirectChatInput(context.Background(), db.ReanchorClaimedDirectChatInputParams{
		DispatchedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}, TaskID: parseUUID(f.active),
	}); err != nil {
		t.Fatal(err)
	}
	var first string
	dbfx.QueryRow(t, `SELECT task_id FROM chat_message WHERE chat_session_id=$1 ORDER BY created_at,id LIMIT 1`, f.session).Scan(&first)
	if first != f.active {
		t.Fatalf("claim moved the original prompt behind its own supplement: first task %s", first)
	}
}

func TestChatNativeSteerPendingHidesWakeupInput(t *testing.T) {
	f := newNativeSteerFixture(t, false, http.StatusOK, nil)
	wakeupID := uuid.NewString()
	dbfx.Exec(t, `UPDATE chat_message SET message_kind='wakeup',wakeup_id=$2 WHERE id=$1`, f.message, wakeupID)
	req := withURLParam(withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/pending-task", nil)), "sessionId", f.session)
	pending := testutil.Decode[PendingChatTaskResponse](t, testHandler.GetPendingChatTask, req, http.StatusOK)
	if pending.TaskID != f.active || pending.SteerTurnID == nil || *pending.SteerTurnID != "turn_active" || pending.CanSupplement {
		t.Fatalf("wrong pending steering capabilities: %+v", pending)
	}
	if len(pending.QueuedTasks) != 1 || pending.QueuedTasks[0].WakeupID != wakeupID || pending.QueuedTasks[0].Content != "" {
		t.Fatalf("wrong queued wakeup projection: %+v", pending.QueuedTasks)
	}
}

func TestChatNativeSteerPreservesPlatformInputs(t *testing.T) {
	for _, input := range []struct {
		name, kind, content string
		channel             bool
	}{
		{"wakeup", "wakeup", "wakeup prompt", false},
		{"onboarding", "onboarding_kickoff", "kickoff prompt", false},
		{"channel", "message", "inbound message", true},
		{"skill", "message", "[/review](slash://skill/selected) review this", false},
	} {
		t.Run(input.name, func(t *testing.T) {
			f := newNativeSteerFixture(t, false, http.StatusOK, nil)
			dbfx.Exec(t, `UPDATE chat_message SET message_kind=$2,content=$3,channel_ingested=$4 WHERE id=$1`,
				f.message, input.kind, input.content, input.channel)
			testutil.Call(t, testHandler.PrioritizeQueuedChatTask, f.request(t, f.queued, f.active)).Want(http.StatusConflict)
			if dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE (id=$1 AND status='running') OR (id=$2 AND status='queued')`, f.active, f.queued) != 2 ||
				f.targets.Load() != 0 || f.posts.Load() != 0 {
				t.Fatalf("native steering consumed the %s input", input.name)
			}
		})
	}
}

func TestChatNativeSteerStaleTargetRetainsInput(t *testing.T) {
	for _, stale := range []string{"task", "turn"} {
		t.Run(stale, func(t *testing.T) {
			f := newNativeSteerFixture(t, false, http.StatusOK, nil)
			expected, turn := f.active, "other_turn"
			if stale == "task" {
				expected = uuid.NewString()
			}
			req := f.request(t, f.queued, expected)
			body, _ := json.Marshal(map[string]string{"expected_active_task_id": expected, "expected_turn_id": turn})
			req.Body = io.NopCloser(bytes.NewReader(body))
			result := testutil.Decode[PrioritizeQueuedChatTaskResponse](t, testHandler.PrioritizeQueuedChatTask, req, http.StatusOK)
			if result.SteerStatus != "rejected" || f.posts.Load() != 0 {
				t.Fatalf("stale target got %+v with %d POSTs", result, f.posts.Load())
			}
			f.transcript(t, false, "rejected")
			var status string
			dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, f.queued).Scan(&status)
			if status != "cancelled" {
				t.Fatalf("steered input can still run as FIFO: %s", status)
			}
		})
	}
}

func TestChatNativeSteerExpiredReservationAfterRestart(t *testing.T) {
	f := newNativeSteerFixture(t, false, http.StatusOK, nil)
	r := chatSteerReceipt{Kind: "chat_steer", Status: "waiting", MessageID: f.message,
		WaitUntil: time.Now().Add(-time.Minute).UnixMilli()}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	// The server stopped after reservation and before obtaining a target.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='cancelled',completed_at=now(),result=$2 WHERE id=$1`, f.queued, raw)
	f.transcript(t, true, "rejected")
	f.prioritize(t, f.active, "rejected")
	f.checkTasks(t, 0, 0)
}

func TestChatNativeSteerRejection(t *testing.T) {
	f := newNativeSteerFixture(t, false, http.StatusConflict, nil)
	f.prioritize(t, f.active, "rejected")
	f.prioritize(t, f.active, "rejected")
	f.transcript(t, false, "rejected")
	f.checkTasks(t, 1, 1)
}

func TestChatNativeSteerAmbiguousReconciliation(t *testing.T) {
	f := newNativeSteerFixture(t, false, http.StatusServiceUnavailable, nil)
	f.prioritize(t, f.active, "unknown")
	f.transcript(t, false, "unknown")
	f.prioritize(t, f.active, "unknown")
	f.echoVisible.Store(true)
	f.transcript(t, true, "submitted")
	f.echoVisible.Store(false)
	f.nativeStatus.Store("applied")
	f.transcript(t, true, "applied")
	f.prioritize(t, f.active, "applied")
	f.checkTasks(t, 1, 1)
}

func TestChatNativeSteerRetrySharesMessageReceipt(t *testing.T) {
	for _, first := range []string{"parent", "child"} {
		t.Run(first, func(t *testing.T) {
			f := newNativeSteerFixture(t, false, http.StatusServiceUnavailable, nil)
			var agentID, runtimeID string
			dbfx.QueryRow(t, `SELECT agent_id,runtime_id FROM agent_task_queue WHERE id=$1`, f.queued).Scan(&agentID, &runtimeID)
			retry := func() string {
				return dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": f.session,
					"parent_task_id": f.queued, "chat_input_task_id": f.queued})
			}
			owner := f.queued
			if first == "child" {
				dbfx.Exec(t, `UPDATE agent_task_queue SET status='failed',result='{"error":"original failure"}' WHERE id=$1`, f.queued)
				owner = retry()
			}
			f.prioritizeTask(t, owner, f.active, "unknown")
			f.transcript(t, false, "unknown")

			duplicate, untouched := retry(), retry()
			f.prioritizeTask(t, duplicate, f.active, "unknown")
			var retired, pending string
			dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, duplicate).Scan(&retired)
			dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, untouched).Scan(&pending)
			if retired != "cancelled" || pending != "queued" {
				t.Fatalf("selected duplicate=%s, unselected sibling=%s", retired, pending)
			}

			f.echoVisible.Store(true)
			f.nativeStatus.Store("applied")
			f.transcript(t, true, "applied")
			f.echoVisible.Store(false)
			f.nativeStatus.Store("")
			f.transcript(t, false, "applied")
			f.prioritizeTask(t, duplicate, f.active, "applied")
			var storedOn string
			dbfx.QueryRow(t, `SELECT id FROM agent_task_queue WHERE chat_session_id=$1 AND result->>'message_id'=$2
				AND result->>'status'='applied'`, f.session, f.message).Scan(&storedOn)
			n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND result->>'kind'='chat_steer'`, f.session)
			if storedOn != owner || n != 1 || f.posts.Load() != 1 || f.targets.Load() != 1 {
				t.Fatalf("receipt owner=%s want=%s, receipts=%d posts=%d target reads=%d", storedOn, owner, n, f.posts.Load(), f.targets.Load())
			}
			if first == "child" && dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1
				AND status='failed' AND result='{"error":"original failure"}'::jsonb`, f.queued) != 1 {
				t.Fatal("steering the child changed the original failure")
			}
		})
	}
}

func nativeSteerLocalStorage(t *testing.T) *storage.LocalStorage {
	t.Helper()
	t.Setenv("LOCAL_UPLOAD_DIR", t.TempDir())
	t.Setenv("LOCAL_UPLOAD_BASE_URL", "")
	local := storage.NewLocalStorageFromEnv()
	if local == nil {
		t.Fatal("could not initialize fixture upload directory")
	}
	previous := testHandler.Storage
	testHandler.Storage = local
	t.Cleanup(func() { testHandler.Storage = previous })
	return local
}

func (f *nativeSteerFixture) upload(t *testing.T, name string, data []byte) AttachmentResponse {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := form.WriteField("chat_session_id", f.session); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/upload-file", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-User-ID", testUserID)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	att := testutil.Decode[AttachmentResponse](t, testHandler.UploadFile, req, http.StatusOK)
	if att.ID == "" {
		t.Fatal("upload did not create an attachment row")
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM attachment WHERE id=$1`, att.ID)
	})
	return att
}

type nativeSteerReadProbe struct {
	storage.Storage
	beforeRead func()
}

func (p nativeSteerReadProbe) GetReader(ctx context.Context, key string) (io.ReadCloser, error) {
	p.beforeRead()
	return p.Storage.GetReader(ctx, key)
}

func TestChatNativeSteerComposerAttachment(t *testing.T) {
	f := newNativeSteerFixture(t, true, http.StatusOK, nil)
	local := nativeSteerLocalStorage(t)
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	att := f.upload(t, "plot.png", raw.Bytes())
	// An earlier message in the same chat owns this upload.
	older := f.upload(t, "old.txt", []byte("earlier turn"))
	dbfx.Exec(t, `UPDATE attachment SET chat_message_id=(SELECT id FROM chat_message WHERE task_id=$1 AND role='user') WHERE id=$2`, f.active, older.ID)
	f.text = "![](" + att.MarkdownURL + ")"
	f.attachments = []string{att.ID}
	path := "/api/chat/sessions/" + f.session + "/messages"
	req := newRequestAs(testUserID, http.MethodPost, path, map[string]any{"content": f.text, "attachment_ids": f.attachments})
	sent := testutil.Decode[SendChatMessageResponse](t, testHandler.SendChatMessage,
		chatPendingCtxAs(t, withURLParam(req, "sessionId", f.session), testUserID), http.StatusCreated)
	if !slices.Equal(sent.AttachmentIDs, f.attachments) || !sent.Queued {
		t.Fatalf("composer send did not queue and bind its upload: %+v", sent)
	}
	f.queued, f.message = sent.TaskID, sent.MessageID
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), testutil.DeleteTasksWhere(`id=$1`), sent.TaskID)
	})
	f.wantContent = []map[string]any{
		{"type": "text", "text": f.text},
		{"type": "image", "source": map[string]any{"type": "url", "url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw.Bytes())}},
	}
	var reads int
	testHandler.Storage = nativeSteerReadProbe{local, func() {
		reads++
		if dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='cancelled' AND result->>'status'='unknown'`, f.queued) != 1 {
			t.Error("attachment opened before the reservation committed")
		}
	}}
	f.prioritize(t, f.active, "submitted")
	f.prioritize(t, f.active, "submitted")
	f.transcript(t, true, "submitted")
	f.checkTasks(t, 1, 1)
	if reads != 1 {
		t.Fatalf("storage reads=%d, want one", reads)
	}
}

func TestChatNativeSteerDocumentAttachments(t *testing.T) {
	const first = "first line\n说明"
	const second = "# Notes\nsecond line"
	for _, tc := range []struct{ name, text, failure string }{
		{"attachment only", "", ""},
		{"mixed text and files", nativeSteerText, ""},
		{"unsupported second file", nativeSteerText, "unsupported"},
		{"missing second file", nativeSteerText, "missing"},
		{"foreign URL", nativeSteerText, "foreign"},
		{"another workspace key", nativeSteerText, "workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNativeSteerFixture(t, false, http.StatusOK, nil)
			local := nativeSteerLocalStorage(t)
			f.text = tc.text
			dbfx.Exec(t, `UPDATE chat_message SET content=$1 WHERE id=$2`, f.text, f.message)
			a := f.upload(t, "first.txt", []byte(first))
			b := f.upload(t, "notes.md", []byte(second))
			f.attachments = []string{a.ID, b.ID}
			dbfx.Exec(t, `UPDATE attachment SET chat_message_id=$1 WHERE id IN ($2,$3)`, f.message, a.ID, b.ID)
			var rawURL string
			dbfx.QueryRow(t, `SELECT url FROM attachment WHERE id=$1`, b.ID).Scan(&rawURL)
			switch tc.failure {
			case "unsupported":
				dbfx.Exec(t, `UPDATE attachment SET filename='notes.zip',content_type='application/zip' WHERE id=$1`, b.ID)
			case "missing":
				local.Delete(t.Context(), local.KeyFromURL(rawURL))
			case "foreign":
				// The local backend can extract the real key from this foreign URL.
				dbfx.Exec(t, `UPDATE attachment SET url=$1 WHERE id=$2`, "https://foreign.example"+rawURL, b.ID)
			case "workspace":
				key := "workspaces/" + uuid.NewString() + "/notes.md"
				foreign, err := local.Upload(t.Context(), key, []byte(second), "text/markdown", "notes.md")
				if err != nil {
					t.Fatal(err)
				}
				dbfx.Exec(t, `UPDATE attachment SET url=$1 WHERE id=$2`, foreign, b.ID)
			}
			if tc.failure != "" {
				f.prioritize(t, f.active, "rejected")
				f.prioritize(t, f.active, "rejected")
				f.transcript(t, false, "rejected")
				f.checkTasks(t, 0, 1)
				return
			}
			f.wantContent = nil
			if f.text != "" {
				f.wantContent = append(f.wantContent, map[string]any{"type": "text", "text": f.text})
			}
			for _, doc := range []struct{ name, mime, content string }{{"first.txt", "text/plain", first}, {"notes.md", "text/markdown", second}} {
				f.wantContent = append(f.wantContent, map[string]any{"type": "document", "title": doc.name, "source": map[string]any{
					"type": "base64", "media_type": doc.mime, "data": base64.StdEncoding.EncodeToString([]byte(doc.content)),
				}})
			}
			f.prioritize(t, f.active, "submitted")
			f.transcript(t, true, "submitted")
			f.checkTasks(t, 1, 1)
		})
	}
}

func TestChatPrioritizeAttachmentOnOtherProvider(t *testing.T) {
	agent := createHandlerTestAgent(t, "FIFO attachment", []byte("[]"))
	session := createHandlerTestChatSession(t, agent)
	active := insertPendingChatTask(t, agent, session, "running")
	task, _, _ := insertQueuedChatInputWithAttachment(t, agent, session, "ordinary input")
	f := nativeSteerFixture{session: session}
	resp := testutil.Decode[PrioritizeQueuedChatTaskResponse](t, testHandler.PrioritizeQueuedChatTask, f.request(t, task, active), http.StatusOK)
	if resp.TaskID != task || resp.ActiveTaskID != active || resp.SteerStatus != "" ||
		dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='queued'`, task) != 1 {
		t.Fatalf("ordinary attachment lost its FIFO task: %+v", resp)
	}
}
