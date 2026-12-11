package handler

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// memoryTaskSupplementClaimGate follows the Redis gate's contract without TTLs.
type memoryTaskSupplementClaimGate struct {
	mu       sync.Mutex
	seq      int
	versions map[string]string
	idle     map[string]TaskSupplementIdleMarker
	// beforeMarkIdle, when set, runs once between a claim's empty database
	// read and its MarkIdle call.
	beforeMarkIdle func()
}

func newMemoryTaskSupplementClaimGate() *memoryTaskSupplementClaimGate {
	return &memoryTaskSupplementClaimGate{versions: map[string]string{}, idle: map[string]TaskSupplementIdleMarker{}}
}

func (g *memoryTaskSupplementClaimGate) Signal(_ context.Context, taskID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seq++
	g.versions[taskID] = fmt.Sprintf("v%d", g.seq)
	return nil
}

func (g *memoryTaskSupplementClaimGate) Load(_ context.Context, taskID string) (string, *TaskSupplementIdleMarker, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	idle, ok := g.idle[taskID]
	if !ok {
		return g.versions[taskID], nil, nil
	}
	return g.versions[taskID], &idle, nil
}

func (g *memoryTaskSupplementClaimGate) MarkIdle(_ context.Context, taskID string, idle TaskSupplementIdleMarker) error {
	g.mu.Lock()
	hook := g.beforeMarkIdle
	g.beforeMarkIdle = nil
	g.mu.Unlock()
	if hook != nil {
		hook()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.idle[taskID] = idle
	return nil
}

func (g *memoryTaskSupplementClaimGate) idleMarker(taskID string) (TaskSupplementIdleMarker, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	idle, ok := g.idle[taskID]
	return idle, ok
}

func useTaskSupplementClaimGate(t *testing.T) *memoryTaskSupplementClaimGate {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	gate := newMemoryTaskSupplementClaimGate()
	previous := testHandler.TaskSupplementClaimGate
	testHandler.TaskSupplementClaimGate = gate
	t.Cleanup(func() { testHandler.TaskSupplementClaimGate = previous })
	return gate
}

func claimSupplement(t *testing.T, req *http.Request) map[string]any {
	t.Helper()
	var got map[string]any
	testutil.Call(t, testHandler.ClaimTaskSupplement, req).Want(http.StatusOK).JSON(&got)
	return got
}

func ownerClaimRequest(taskID string, body any) *http.Request {
	return withURLParam(newOwnerDaemonRequest(http.MethodPost, "/claim", body), "taskId", taskID)
}

// insertUnsignalledSupplement writes a pending supplement the way no
// production path does: without signalling the gate.
func insertUnsignalledSupplement(t *testing.T, f supplementFixture, content string) string {
	t.Helper()
	commentID := dbfx.Comment(t, f.issueID, content)
	dbfx.Exec(t, `
		INSERT INTO task_supplement (task_id, workspace_id, issue_id, comment_id, author_id, client_request_id, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'pending')
	`, f.taskID, testWorkspaceID, f.issueID, commentID, testUserID, uuid.NewString())
	return commentID
}

func TestTaskSupplementClaimGateAnswersIdlePollsUntilSignalled(t *testing.T) {
	gate := useTaskSupplementClaimGate(t)
	f := newSupplementFixture(t, "codex", "running", true)

	if got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{})); len(got) != 0 {
		t.Fatalf("empty queue claim = %+v", got)
	}
	idle, ok := gate.idleMarker(f.taskID)
	if !ok || idle.WorkspaceID != testWorkspaceID || idle.RuntimeOwnerID != testUserID || idle.IncludeAgentAuthored {
		t.Fatalf("idle marker = %+v (recorded %v)", idle, ok)
	}

	// A poll the gate answers never reads the database, so it cannot see a
	// row that skipped the signal.
	hidden := insertUnsignalledSupplement(t, f, "written without a signal")
	if got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{})); len(got) != 0 {
		t.Fatalf("gated poll read the database: %+v", got)
	}

	// Every production write signals, which sends the next poll back to the
	// database. The queue then drains in order.
	var sent CommentResponse
	supplementRequest(t, f, uuid.NewString(), "signalled addition").Want(http.StatusCreated).JSON(&sent)
	for _, want := range []string{hidden, sent.ID} {
		got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{}))
		if got["comment_id"] != want {
			t.Fatalf("claim = %+v, want comment %s", got, want)
		}
	}
	if got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{})); len(got) != 0 {
		t.Fatalf("drained queue claim = %+v", got)
	}
}

// A supplement committed after a poll's empty database read, but before that
// poll records its idle marker, must not be hidden by the marker.
func TestTaskSupplementClaimGateSignalDuringEmptyRead(t *testing.T) {
	gate := useTaskSupplementClaimGate(t)
	f := newSupplementFixture(t, "codex", "running", true)
	var sent CommentResponse
	gate.beforeMarkIdle = func() {
		supplementRequest(t, f, uuid.NewString(), "landed during the read").Want(http.StatusCreated).JSON(&sent)
	}
	if got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{})); len(got) != 0 {
		t.Fatalf("racing claim = %+v, want the empty read's answer", got)
	}
	if sent.ID == "" {
		t.Fatal("the racing supplement was never written")
	}
	if got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{})); got["comment_id"] != sent.ID {
		t.Fatalf("claim after the race = %+v, want comment %s", got, sent.ID)
	}
}

// The gate re-runs the route's authorization; a caller the database path
// would refuse still gets the database path's refusal.
func TestTaskSupplementClaimGateRechecksTheCaller(t *testing.T) {
	useTaskSupplementClaimGate(t)
	f := newSupplementFixture(t, "codex", "running", true)
	if got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{})); len(got) != 0 {
		t.Fatalf("owner claim = %+v", got)
	}

	otherDaemon := withURLParam(newDaemonTokenRequest(http.MethodPost, "/claim", map[string]any{}, testWorkspaceID, "another-daemon"), "taskId", f.taskID)
	testutil.Call(t, testHandler.ClaimTaskSupplement, otherDaemon).Want(http.StatusNotFound)

	stranger := ownerClaimRequest(f.taskID, map[string]any{})
	stranger.Header.Set("X-User-ID", uuid.NewString())
	testutil.Call(t, testHandler.ClaimTaskSupplement, stranger).Want(http.StatusNotFound)

	// A task token never takes the gate's answer: the database path, and its
	// bound-workspace rule, decide. Reaching the database is visible here
	// because only that path sees a row written without a signal.
	hidden := insertUnsignalledSupplement(t, f, "visible only to the database path")
	taskToken := withURLParam(agentRequest(http.MethodPost, "/claim", map[string]any{}, f.agentID, f.taskID), "taskId", f.taskID)
	if got := claimSupplement(t, taskToken); got["comment_id"] != hidden {
		t.Fatalf("task-token claim = %+v, want the database path's comment %s", got, hidden)
	}
}

// A daemon that cannot render agent-authored messages sees a different queue,
// so its idle marker does not answer a daemon that can.
func TestTaskSupplementClaimGateKeepsTheAuthorFilter(t *testing.T) {
	gate := useTaskSupplementClaimGate(t)
	f := newAgentSteerFixture(t)
	created := postAgentComment(t, f.issueID, f.callerAgent, f.callerTask, map[string]any{
		"content": agentMention("Target", f.agentID) + " only fix web", "steer": true,
	})
	if !steeredAgent(created, f.agentID) {
		t.Fatalf("not steered: %+v", created.TriggerOutcomes)
	}
	for range 2 {
		if got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{})); len(got) != 0 {
			t.Fatalf("old-daemon claim = %+v, want nothing", got)
		}
	}
	if idle, ok := gate.idleMarker(f.taskID); !ok || idle.IncludeAgentAuthored {
		t.Fatalf("old-daemon idle marker = %+v (recorded %v)", idle, ok)
	}
	got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{
		"capabilities": []string{protocol.DaemonCapabilityTaskSupplementAuthorV1},
	}))
	if got["comment_id"] != created.ID || got["author_type"] != "agent" {
		t.Fatalf("author-aware claim = %+v, want comment %s", got, created.ID)
	}
}

func TestTaskSupplementClaimGateChatGuidance(t *testing.T) {
	gate := useTaskSupplementClaimGate(t)
	sessionID, taskID, _ := newChatSupplementFixture(t, true)
	if got := claimSupplement(t, ownerClaimRequest(taskID, nil)); len(got) != 0 {
		t.Fatalf("empty chat claim = %+v", got)
	}
	if _, ok := gate.idleMarker(taskID); !ok {
		t.Fatal("empty chat claim recorded no idle marker")
	}
	sent := sendChatGuidance(t, sessionID, map[string]any{"steer": true, "content": "switch to the new branch"})
	if !sent.Steered {
		t.Fatalf("guidance was not steered: %+v", sent)
	}
	got := claimSupplement(t, ownerClaimRequest(taskID, nil))
	if got["comment_id"] != sent.MessageID || got["content"] != "switch to the new branch" {
		t.Fatalf("chat claim = %+v, want message %s", got, sent.MessageID)
	}
}

func TestTaskSupplementClaimGateOnlyRemembersRunningTasks(t *testing.T) {
	gate := useTaskSupplementClaimGate(t)
	f := newSupplementFixture(t, "codex", "dispatched", true)
	if got := claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{})); len(got) != 0 {
		t.Fatalf("dispatched claim = %+v", got)
	}
	if idle, ok := gate.idleMarker(f.taskID); ok {
		t.Fatalf("a task that is not running recorded %+v", idle)
	}
}

// A run with neither an issue nor a chat session keeps the full resolver's
// answer.
func TestTaskSupplementClaimWithoutSourceUsesTheFullResolver(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "supplement-sourceless", testutil.Cols{"provider": "codex"})
	agentID := dbfx.Agent(t, "Supplement sourceless", runtimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": nil, "status": "running", "started_at": testutil.Raw("now()")})
	testutil.Call(t, testHandler.ClaimTaskSupplement, ownerClaimRequest(taskID, map[string]any{})).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.ClaimTaskSupplement, ownerClaimRequest(uuid.NewString(), map[string]any{})).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.ClaimTaskSupplement, ownerClaimRequest("not-a-uuid", map[string]any{})).Want(http.StatusBadRequest)
}

func TestRedisTaskSupplementClaimGate(t *testing.T) {
	rdb := newRedisTestClient(t)
	ctx := context.Background()
	gate := NewRedisTaskSupplementClaimGate(rdb)
	const taskID = "0199a4e8-22ce-7b01-bba5-000000000001"

	version, idle, err := gate.Load(ctx, taskID)
	if err != nil || version != "" || idle != nil {
		t.Fatalf("cold load = %q, %+v, %v", version, idle, err)
	}
	marker := TaskSupplementIdleMarker{Version: version, WorkspaceID: "ws", RuntimeDaemonID: "d", RuntimeOwnerID: "o", IncludeAgentAuthored: true}
	if err := gate.MarkIdle(ctx, taskID, marker); err != nil {
		t.Fatal(err)
	}
	version, idle, err = gate.Load(ctx, taskID)
	if err != nil || idle == nil || *idle != marker || idle.Version != version {
		t.Fatalf("load after mark = %q, %+v, %v", version, idle, err)
	}

	if err := gate.Signal(ctx, taskID); err != nil {
		t.Fatal(err)
	}
	first, idle, err := gate.Load(ctx, taskID)
	if err != nil || first == "" || idle == nil || idle.Version == first {
		t.Fatalf("signal left the marker current: %q, %+v, %v", first, idle, err)
	}
	if err := gate.Signal(ctx, taskID); err != nil {
		t.Fatal(err)
	}
	if second, _, _ := gate.Load(ctx, taskID); second == "" || second == first {
		t.Fatalf("repeated signals produced versions %q then %q", first, second)
	}

	if ttl := rdb.TTL(ctx, taskSupplementIdleKey(taskID)).Val(); ttl <= 0 || ttl > taskSupplementIdleTTL {
		t.Fatalf("idle TTL = %v", ttl)
	}
	if ttl := rdb.TTL(ctx, taskSupplementVersionKey(taskID)).Val(); ttl <= taskSupplementIdleTTL || ttl > taskSupplementVersionTTL {
		t.Fatalf("version TTL = %v", ttl)
	}

	if err := rdb.Set(ctx, taskSupplementIdleKey(taskID), "{not json", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if _, idle, err := gate.Load(ctx, taskID); err != nil || idle != nil {
		t.Fatalf("unreadable marker = %+v, %v", idle, err)
	}
}

func TestTaskSupplementClaimGateKeysShareClusterHashTag(t *testing.T) {
	const taskID = "0199a4e8-22ce-7b01-bba5-000000000001"
	want := redisClusterHashTag(taskSupplementVersionKey(taskID))
	if want != taskID {
		t.Fatalf("version key hash tag = %q, want the task id", want)
	}
	if got := redisClusterHashTag(taskSupplementIdleKey(taskID)); got != want {
		t.Fatalf("idle key hash tag = %q, want %q; Load reads both keys in one MGET", got, want)
	}
}
