package handler

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/prometheus/client_golang/prometheus"

	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// MUL-11279: the server tells the daemon how often to report each run's
// transcript. A run someone is reading (or a chat reply) keeps the live
// interval; any other run reports on the slow one.

type memoryTaskTranscriptWatch struct {
	mu      sync.Mutex
	watched map[string]bool
	err     error
	calls   int
}

func (m *memoryTaskTranscriptWatch) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *memoryTaskTranscriptWatch) Watch(_ context.Context, taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.err != nil {
		return m.err
	}
	m.watched[taskID] = true
	return nil
}

func (m *memoryTaskTranscriptWatch) Watched(_ context.Context, taskID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.err != nil {
		return false, m.err
	}
	return m.watched[taskID], nil
}

func handlerWithWatch(watch TaskTranscriptWatch) *Handler {
	h := *testHandler
	h.TaskTranscriptWatch = watch
	h.TaskMessageSlowFlushInterval = 0
	return &h
}

// reportInterval reports one message and returns the interval the response
// asked for (0 when it named none).
func reportInterval(t *testing.T, h *Handler, taskID string, seq int) int64 {
	t.Helper()
	var resp TaskMessageBatchResponse
	testutil.Call(t, h.ReportTaskMessages, batchMessagesRequest(t, taskID, []any{
		map[string]any{"seq": seq, "type": "text", "content": "hello"},
	})).Want(http.StatusOK).JSON(&resp)
	if resp.Status != "ok" {
		t.Fatalf("status = %q, want ok", resp.Status)
	}
	return resp.FlushIntervalMs
}

func TestReportTaskMessagesSetsFlushInterval(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "flush interval agent", runtimeID)
	running := func(column, id string) string {
		return dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": runtimeID, "status": "running", "started_at": testutil.Raw("now()"), column: id,
		})
	}
	issueTask := running("issue_id", dbfx.Issue(t, "flush interval issue"))
	chatTask := running("chat_session_id", dbfx.ChatSession(t, agentID))

	watch := &memoryTaskTranscriptWatch{watched: map[string]bool{}}
	h := handlerWithWatch(watch)

	if got := reportInterval(t, h, issueTask, 1); got != 2000 {
		t.Fatalf("unwatched issue run interval = %dms, want the 2000ms default", got)
	}
	h.TaskMessageSlowFlushInterval = 5 * time.Second
	if got := reportInterval(t, h, issueTask, 2); got != 5000 {
		t.Fatalf("unwatched issue run interval = %dms, want the configured 5000ms", got)
	}
	calls := watch.callCount()
	if got := reportInterval(t, h, chatTask, 1); got != 150 {
		t.Fatalf("chat run interval = %dms, want 150ms", got)
	}
	if watch.callCount() != calls {
		t.Fatal("a chat run's report read the watch store")
	}

	// Opening the run moves it to the live interval on its next report.
	read := withURLParam(newRequest(http.MethodGet, "/api/tasks/"+issueTask+"/messages", nil), "taskId", issueTask)
	read = read.WithContext(middleware.SetMemberContext(read.Context(), testWorkspaceID, db.Member{}))
	testutil.Call(t, h.ListTaskMessagesByUser, read).Want(http.StatusOK)
	if got := reportInterval(t, h, issueTask, 3); got != 150 {
		t.Fatalf("watched issue run interval = %dms, want 150ms", got)
	}

	// A watch store that cannot answer keeps the live interval.
	watch.err = errors.New("redis down")
	other := running("issue_id", dbfx.Issue(t, "flush interval unreadable watch"))
	if got := reportInterval(t, h, other, 1); got != 150 {
		t.Fatalf("interval with an unreadable watch = %dms, want 150ms", got)
	}

	// The rollback setting keeps every run live without touching Redis, so
	// it still works when Redis is what is failing.
	h.TaskMessageSlowFlushInterval = 150 * time.Millisecond
	calls = watch.callCount()
	if got := reportInterval(t, h, other, 2); got != 150 {
		t.Fatalf("interval with the slow tier off = %dms, want 150ms", got)
	}
	if watch.callCount() != calls {
		t.Fatal("a report read the watch store with the slow tier off")
	}

	// Without a watch store the server has no say and the daemon keeps its
	// own interval.
	if got := reportInterval(t, handlerWithWatch(nil), other, 3); got != 0 {
		t.Fatalf("interval without a watch store = %dms, want none", got)
	}
}

func TestListTaskMessagesByUserWatchesOnlyRunsThatNeedIt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "watch agent", runtimeID)
	task := func(status string) string {
		return dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": runtimeID, "status": status, "started_at": testutil.Raw("now()"),
			"issue_id": dbfx.Issue(t, "watch "+status),
		})
	}
	runningTask, completedTask := task("running"), task("completed")
	chatTask := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "status": "running", "started_at": testutil.Raw("now()"),
		"chat_session_id": dbfx.ChatSession(t, agentID),
	})

	watch := &memoryTaskTranscriptWatch{watched: map[string]bool{}}
	h := handlerWithWatch(watch)
	read := func(taskID string) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)
		req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{}))
		testutil.Call(t, h.ListTaskMessagesByUser, req).Want(http.StatusOK)
	}
	for _, taskID := range []string{runningTask, completedTask} {
		read(taskID)
	}
	if !watch.watched[runningTask] {
		t.Fatal("reading a running task did not watch it")
	}
	if watch.watched[completedTask] {
		t.Fatal("reading a finished task watched it")
	}

	// A chat run is always live, and so is every run with the slow tier off:
	// neither read writes a mark nothing would read.
	calls := watch.callCount()
	read(chatTask)
	h.TaskMessageSlowFlushInterval = 150 * time.Millisecond
	read(runningTask)
	if watch.callCount() != calls {
		t.Fatal("a read wrote a watch mark no report reads")
	}
}

// The daemon retries a batch under the same keys. The retry must store each
// message once, and the ids must stay UUIDv7 like unkeyed ones (#7220).
func TestReportTaskMessagesRetriedDaemonBatchStoresOnce(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "daemon-retry")
	key := uuid.Must(uuid.NewV7()).String()
	h := handlerWithWatch(nil)
	h.Metrics = obsmetrics.NewBusinessMetrics()
	for range 2 {
		req := testutil.JSONRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/messages", map[string]any{
			"messages":          []any{map[string]any{"seq": 1, "type": "text", "content": "once", "idempotency_key": key}},
			"flush_interval_ms": 2000,
		})
		req.Header.Set("X-User-ID", testUserID)
		testutil.Call(t, h.ReportTaskMessages, testutil.WithURLParams(req, "taskId", taskID)).Want(http.StatusOK)
	}
	// Both reports count: the metric measures report rate, not storage.
	if count, sum := batchRowsObservedWithTier(t, h.Metrics, "slow"); count != 2 || sum != 2 {
		t.Fatalf("slow-tier batches: count=%d sum=%v, want two reports of one message", count, sum)
	}
	var ids []string
	rows, err := testPool.Query(context.Background(), `SELECT id::text FROM task_message WHERE task_id = $1`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("stored %d rows for one keyed message, want 1", len(ids))
	}
	if v := uuid.MustParse(ids[0]).Version(); v != 7 {
		t.Fatalf("keyed message id version = %d, want 7", v)
	}
}

// batchRowsObservedWithTier reads the task message batch histogram for one
// flush tier.
func batchRowsObservedWithTier(t *testing.T, m *obsmetrics.BusinessMetrics, tier string) (uint64, float64) {
	t.Helper()
	registry := prometheus.NewRegistry()
	registry.MustRegister(m.Collectors()...)
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	var count uint64
	var sum float64
	for _, family := range families {
		if family.GetName() != "multica_task_message_batch_rows" {
			continue
		}
		for _, metric := range family.Metric {
			for _, label := range metric.Label {
				if label.GetName() == "flush_tier" && label.GetValue() == tier {
					count += metric.GetHistogram().GetSampleCount()
					sum += metric.GetHistogram().GetSampleSum()
				}
			}
		}
	}
	return count, sum
}

func TestTaskMessageID(t *testing.T) {
	taskA := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	taskB := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	key := uuid.Must(uuid.NewV7())

	id := taskMessageID(taskA, key.String())
	if id.Version() != 7 || id.Variant() != uuid.RFC4122 {
		t.Fatalf("id %s for a UUIDv7 key: version %d variant %v, want a v7 RFC 4122 id", id, id.Version(), id.Variant())
	}
	if string(id[:6]) != string(key[:6]) {
		t.Fatalf("id %s does not keep the key's time prefix %s", id, key)
	}
	if again := taskMessageID(taskA, key.String()); again != id {
		t.Fatalf("same task and key derived %s then %s", id, again)
	}
	if other := taskMessageID(taskB, key.String()); other == id {
		t.Fatal("the same key in two tasks derived the same id")
	}
	// Provider event keys keep their existing derivation.
	if got, want := taskMessageID(taskA, "qoder:evt_1"), uuid.NewSHA1(uuid.UUID(taskA.Bytes), []byte("qoder:evt_1")); got != want {
		t.Fatalf("provider key id = %s, want %s", got, want)
	}
}

func TestRedisTaskTranscriptWatch(t *testing.T) {
	rdb := newRedisTestClient(t)
	ctx := context.Background()
	watch := NewRedisTaskTranscriptWatch(rdb)
	taskID := uuid.NewString()

	if watched, err := watch.Watched(ctx, taskID); err != nil || watched {
		t.Fatalf("Watched before Watch = %v, %v; want false", watched, err)
	}
	if err := watch.Watch(ctx, taskID); err != nil {
		t.Fatal(err)
	}
	if watched, err := watch.Watched(ctx, taskID); err != nil || !watched {
		t.Fatalf("Watched after Watch = %v, %v; want true", watched, err)
	}
	if ttl := rdb.TTL(ctx, taskTranscriptWatchKey(taskID)).Val(); ttl <= 0 || ttl > taskTranscriptWatchTTL {
		t.Fatalf("watch TTL = %s, want within %s", ttl, taskTranscriptWatchTTL)
	}
}

// A replica renews the mark of every run its clients are subscribed to, and
// writes nothing while the slow tier is off.
func TestWatchSubscribedTaskTranscripts(t *testing.T) {
	watch := &memoryTaskTranscriptWatch{watched: map[string]bool{}}
	h := &Handler{TaskTranscriptWatch: watch}
	h.WatchSubscribedTaskTranscripts(context.Background(), []string{"task-a", "task-b"})
	if !watch.watched["task-a"] || !watch.watched["task-b"] {
		t.Fatalf("watched = %v, want both subscribed runs", watch.watched)
	}

	h.TaskMessageSlowFlushInterval = 150 * time.Millisecond
	calls := watch.callCount()
	h.WatchSubscribedTaskTranscripts(context.Background(), []string{"task-c"})
	if watch.callCount() != calls {
		t.Fatal("renewed marks with the slow tier off")
	}
	if TaskTranscriptWatchRefreshInterval >= taskTranscriptWatchTTL {
		t.Fatalf("refresh interval %s must be shorter than the mark's %s TTL", TaskTranscriptWatchRefreshInterval, taskTranscriptWatchTTL)
	}
}
