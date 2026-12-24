package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// redisRoundTripRecorder is a go-redis hook that records every round trip the
// client makes (a standalone command or a whole pipeline), optionally delays
// each one, and can fail the SET inside a pipeline.
type redisRoundTripRecorder struct {
	mu           sync.Mutex
	singles      []string
	pipelines    [][]string
	pipelineKeys [][]string

	delay      time.Duration
	failSetErr error
}

func (r *redisRoundTripRecorder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (r *redisRoundTripRecorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		r.mu.Lock()
		r.singles = append(r.singles, cmd.Name())
		r.mu.Unlock()
		if r.delay > 0 {
			time.Sleep(r.delay)
		}
		return next(ctx, cmd)
	}
}

func (r *redisRoundTripRecorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		names := make([]string, len(cmds))
		keys := make([]string, len(cmds))
		for i, cmd := range cmds {
			names[i] = cmd.Name()
			if args := cmd.Args(); len(args) > 1 {
				keys[i] = fmt.Sprint(args[1])
			}
		}
		r.mu.Lock()
		r.pipelines = append(r.pipelines, names)
		r.pipelineKeys = append(r.pipelineKeys, keys)
		r.mu.Unlock()
		if r.delay > 0 {
			time.Sleep(r.delay)
		}
		err := next(ctx, cmds)
		if r.failSetErr != nil {
			for _, cmd := range cmds {
				if cmd.Name() == "set" {
					cmd.SetErr(r.failSetErr)
				}
			}
		}
		return err
	}
}

func (r *redisRoundTripRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.singles = nil
	r.pipelines = nil
	r.pipelineKeys = nil
}

func (r *redisRoundTripRecorder) keysSnapshot() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]string(nil), r.pipelineKeys...)
}

func (r *redisRoundTripRecorder) snapshot() (singles []string, pipelines [][]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.singles...), append([][]string(nil), r.pipelines...)
}

// newRedisHeartbeatHandler builds a DB-free handler whose heartbeat stores all
// share rdb, the way the router wires them when Redis is configured.
func newRedisHeartbeatHandler(rdb redis.UniversalClient, scheduler HeartbeatScheduler) *Handler {
	return &Handler{
		LivenessStore:         NewRedisLivenessStore(rdb),
		UpdateStore:           NewRedisUpdateStore(rdb),
		ModelListStore:        NewRedisModelListStore(rdb),
		LocalSkillListStore:   NewRedisLocalSkillListStore(rdb),
		LocalSkillImportStore: NewRedisLocalSkillImportStore(rdb),
		HeartbeatScheduler:    scheduler,
	}
}

// freshOnlineLeaseIdentity returns a WS identity whose lease says the runtime
// is online and was written to the DB just now, so a successful heartbeat
// needs no DB write at all.
func freshOnlineLeaseIdentity(runtimeID string) daemonws.ClientIdentity {
	return daemonws.ClientIdentity{
		RuntimeIDs: []string{runtimeID},
		RuntimeLeases: map[string]*daemonws.RuntimeLease{
			runtimeID: daemonws.NewRuntimeLease("", "online", time.Now(), true),
		},
	}
}

func TestHeartbeatRedisPipeline_RequiresOneSharedRedisClient(t *testing.T) {
	// Clients are never dialed here; only their identity matters.
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	other := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() {
		rdb.Close()
		other.Close()
	})

	if got := newRedisHeartbeatHandler(rdb, nil).heartbeatRedisPipeline(); got != rdb {
		t.Fatalf("all stores on one Redis client: pipeline client = %v, want the shared client", got)
	}

	inMemory := &Handler{
		LivenessStore:         NewNoopLivenessStore(),
		UpdateStore:           NewInMemoryUpdateStore(),
		ModelListStore:        NewInMemoryModelListStore(),
		LocalSkillListStore:   NewInMemoryLocalSkillListStore(),
		LocalSkillImportStore: NewInMemoryLocalSkillImportStore(),
	}
	if got := inMemory.heartbeatRedisPipeline(); got != nil {
		t.Fatal("in-memory stores without Redis must keep the per-store heartbeat path")
	}

	mixed := newRedisHeartbeatHandler(rdb, nil)
	mixed.ModelListStore = NewInMemoryModelListStore()
	if got := mixed.heartbeatRedisPipeline(); got != nil {
		t.Fatal("a store that is not Redis-backed must disable the pipeline")
	}

	split := newRedisHeartbeatHandler(rdb, nil)
	split.LocalSkillImportStore = NewRedisLocalSkillImportStore(other)
	if got := split.heartbeatRedisPipeline(); got != nil {
		t.Fatal("stores on different Redis clients cannot share one pipeline")
	}

	if round := inMemory.runHeartbeatRedisRound(context.Background(), "runtime-1", "runtime-1"); round != nil {
		t.Fatalf("runHeartbeatRedisRound without a shared client = %+v, want nil", round)
	}
}

// TestDaemonWSHeartbeat_OneRedisRoundTrip is the acceptance check for the
// pipeline: a steady-state heartbeat makes exactly one Redis round trip that
// carries the liveness write and all four pending-work probes.
func TestDaemonWSHeartbeat_OneRedisRoundTrip(t *testing.T) {
	rdb := newRedisTestClient(t)
	recorder := &redisRoundTripRecorder{}
	rdb.AddHook(recorder)
	scheduler := &recordingHeartbeatScheduler{}
	h := newRedisHeartbeatHandler(rdb, scheduler)
	runtimeID := uuid.NewString()

	recorder.reset()
	ack, err := h.HandleDaemonWSHeartbeat(context.Background(), freshOnlineLeaseIdentity(runtimeID), runtimeID, protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID})
	if err != nil {
		t.Fatalf("HandleDaemonWSHeartbeat: %v", err)
	}
	if ack == nil || ack.RuntimeID != runtimeID || ack.Status != "ok" {
		t.Fatalf("ack = %+v, want ok for %s", ack, runtimeID)
	}

	singles, pipelines := recorder.snapshot()
	if len(singles) != 0 || len(pipelines) != 1 {
		t.Fatalf("Redis round trips: standalone=%v pipelines=%v, want exactly one pipeline", singles, pipelines)
	}
	if got, want := strings.Join(pipelines[0], ","), "set,zcard,zcard,zcard,zcard"; got != want {
		t.Fatalf("pipelined commands = %s, want %s", got, want)
	}
	if len(scheduler.ids) != 0 {
		t.Fatalf("a fresh online runtime scheduled %d DB writes, want 0", len(scheduler.ids))
	}

	alive, ok := h.LivenessStore.IsAliveBatch(context.Background(), []string{runtimeID})
	if !ok || !alive[runtimeID] {
		t.Fatalf("liveness after pipelined heartbeat: ok=%v alive=%v, want alive", ok, alive)
	}
	ttl, err := rdb.TTL(context.Background(), runtimeLivenessKey(runtimeID)).Result()
	if err != nil {
		t.Fatalf("TTL: %v", err)
	}
	if ttl <= 0 || ttl > runtimeLivenessTTL {
		t.Fatalf("liveness TTL = %s, want within (0, %s]", ttl, runtimeLivenessTTL)
	}
}

// TestDaemonHTTPHeartbeat_OneRedisRoundTrip covers the HTTP entry, which
// shares the pipelined round with the WS path. An HTTP heartbeat may name its
// runtime with a non-canonical UUID spelling: the liveness key must use the
// canonical ID (what recordHeartbeat touched) and the pending probes the ID as
// sent (what processHeartbeat probed), as the per-store calls did.
func TestDaemonHTTPHeartbeat_OneRedisRoundTrip(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	rdb := newRedisTestClient(t)
	recorder := &redisRoundTripRecorder{}
	rdb.AddHook(recorder)

	runtimeID := createRuntimeLocalSkillTestRuntime(t, testUserID)
	sentID := strings.ToUpper(runtimeID)

	h := *testHandler
	stores := newRedisHeartbeatHandler(rdb, &recordingHeartbeatScheduler{})
	h.LivenessStore = stores.LivenessStore
	h.UpdateStore = stores.UpdateStore
	h.ModelListStore = stores.ModelListStore
	h.LocalSkillListStore = stores.LocalSkillListStore
	h.LocalSkillImportStore = stores.LocalSkillImportStore
	h.HeartbeatScheduler = stores.HeartbeatScheduler

	recorder.reset()
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/heartbeat", map[string]any{
		"runtime_id": sentID,
	})
	testutil.Call(t, h.DaemonHeartbeat, req).Want(http.StatusOK)

	singles, pipelines := recorder.snapshot()
	if len(singles) != 0 || len(pipelines) != 1 {
		t.Fatalf("Redis round trips: standalone=%v pipelines=%v, want exactly one pipeline", singles, pipelines)
	}
	if got, want := strings.Join(pipelines[0], ","), "set,zcard,zcard,zcard,zcard"; got != want {
		t.Fatalf("pipelined commands = %s, want %s", got, want)
	}
	wantKeys := []string{
		runtimeLivenessKey(runtimeID),
		updatePendingKey(sentID),
		modelListPendingKey(sentID),
		localSkillListPendingKey(sentID),
		localSkillImportPendingKey(sentID),
	}
	if got, want := strings.Join(recorder.keysSnapshot()[0], " "), strings.Join(wantKeys, " "); got != want {
		t.Fatalf("pipelined keys = %s, want %s", got, want)
	}
}

// TestDaemonWSHeartbeat_PipelinedProbesFindQueuedWork checks that each
// pipelined probe reads the same queue as its store's HasPending: work queued
// in every store is found and claimed by the next heartbeat.
func TestDaemonWSHeartbeat_PipelinedProbesFindQueuedWork(t *testing.T) {
	rdb := newRedisTestClient(t)
	ctx := context.Background()
	h := newRedisHeartbeatHandler(rdb, &recordingHeartbeatScheduler{})
	runtimeID := uuid.NewString()

	update, err := h.UpdateStore.Create(ctx, runtimeID, "", "v9.9.9", "user-1", false)
	if err != nil {
		t.Fatalf("create update: %v", err)
	}
	models, err := h.ModelListStore.Create(ctx, runtimeID)
	if err != nil {
		t.Fatalf("create model list request: %v", err)
	}
	skills, err := h.LocalSkillListStore.Create(ctx, runtimeID, false)
	if err != nil {
		t.Fatalf("create local skill list request: %v", err)
	}
	imported, err := h.LocalSkillImportStore.Create(ctx, LocalSkillImportRequestInput{
		RuntimeID: runtimeID,
		CreatorID: "user-1",
		SkillKey:  "review-helper",
	})
	if err != nil {
		t.Fatalf("create local skill import request: %v", err)
	}

	ack, err := h.HandleDaemonWSHeartbeat(ctx, freshOnlineLeaseIdentity(runtimeID), runtimeID, protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID})
	if err != nil {
		t.Fatalf("HandleDaemonWSHeartbeat: %v", err)
	}
	if ack.PendingUpdate == nil || ack.PendingUpdate.ID != update.ID {
		t.Fatalf("pending_update = %+v, want %s", ack.PendingUpdate, update.ID)
	}
	if ack.PendingModelList == nil || ack.PendingModelList.ID != models.ID {
		t.Fatalf("pending_model_list = %+v, want %s", ack.PendingModelList, models.ID)
	}
	if ack.PendingLocalSkills == nil || ack.PendingLocalSkills.ID != skills.ID {
		t.Fatalf("pending_local_skills = %+v, want %s", ack.PendingLocalSkills, skills.ID)
	}
	if ack.PendingLocalSkillImport == nil || ack.PendingLocalSkillImport.ID != imported.ID {
		t.Fatalf("pending_local_skill_import = %+v, want %s", ack.PendingLocalSkillImport, imported.ID)
	}
}

// TestDaemonWSHeartbeat_PipelinedTouchFailureFallsBackToDB keeps the existing
// Touch contract on the pipelined path: when the liveness write fails, the
// beat falls back to scheduling the DB heartbeat write.
func TestDaemonWSHeartbeat_PipelinedTouchFailureFallsBackToDB(t *testing.T) {
	rdb := newRedisTestClient(t)
	rdb.AddHook(&redisRoundTripRecorder{failSetErr: errors.New("injected liveness failure")})
	scheduler := &recordingHeartbeatScheduler{}
	h := newRedisHeartbeatHandler(rdb, scheduler)
	runtimeID := uuid.NewString()

	ack, err := h.HandleDaemonWSHeartbeat(context.Background(), freshOnlineLeaseIdentity(runtimeID), runtimeID, protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID})
	if err != nil {
		t.Fatalf("HandleDaemonWSHeartbeat: %v", err)
	}
	if ack == nil || ack.Status != "ok" {
		t.Fatalf("ack = %+v, want ok", ack)
	}
	if len(scheduler.ids) != 1 || uuidToString(scheduler.ids[0]) != runtimeID {
		t.Fatalf("scheduled DB writes = %v, want one for %s after the liveness write failed", scheduler.ids, runtimeID)
	}
}

// TestDaemonWSHeartbeat_SlowRedisDoesNotBlockClaim injects 200ms of latency
// into every Redis round trip and checks that a tasks.claim sent right after a
// heartbeat on the same connection is answered without waiting for it.
func TestDaemonWSHeartbeat_SlowRedisDoesNotBlockClaim(t *testing.T) {
	const redisLatency = 200 * time.Millisecond
	rdb := newRedisTestClient(t)
	rdb.AddHook(&redisRoundTripRecorder{delay: redisLatency})
	h := newRedisHeartbeatHandler(rdb, &recordingHeartbeatScheduler{})
	runtimeID := uuid.NewString()

	hub := daemonws.NewHub()
	hub.SetHeartbeatHandler(h.HandleDaemonWSHeartbeat)
	hub.SetRPCHandler(func(_ context.Context, _ daemonws.ClientIdentity, method string, _ json.RawMessage) (int, json.RawMessage, error) {
		return http.StatusOK, json.RawMessage(`{"method":"` + method + `"}`), nil
	})
	identity := freshOnlineLeaseIdentity(runtimeID)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, identity)
	}))
	t.Cleanup(server.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })

	write := func(eventType string, payload any) {
		t.Helper()
		frame, err := json.Marshal(protocol.Message{Type: eventType, Payload: mustMarshalJSON(t, payload)})
		if err != nil {
			t.Fatalf("marshal %s: %v", eventType, err)
		}
		if err := conn.WriteMessage(websocket.TextMessage, frame); err != nil {
			t.Fatalf("write %s: %v", eventType, err)
		}
	}
	read := func() protocol.Message {
		t.Helper()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatalf("SetReadDeadline: %v", err)
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage: %v", err)
		}
		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		return msg
	}

	start := time.Now()
	write(protocol.EventDaemonHeartbeat, protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID})
	write(protocol.EventDaemonRPCRequest, protocol.RPCRequestPayload{RequestID: "claim-1", Method: "tasks.claim"})

	first := read()
	claimLatency := time.Since(start)
	if first.Type != protocol.EventDaemonRPCResponse {
		t.Fatalf("first frame = %q after %s, want the tasks.claim response ahead of the slow heartbeat", first.Type, claimLatency)
	}
	if claimLatency >= redisLatency {
		t.Fatalf("tasks.claim answered after %s, want under the injected %s Redis latency", claimLatency, redisLatency)
	}

	second := read()
	if second.Type != protocol.EventDaemonHeartbeatAck {
		t.Fatalf("second frame = %q, want %q", second.Type, protocol.EventDaemonHeartbeatAck)
	}
	if ackLatency := time.Since(start); ackLatency < redisLatency {
		t.Fatalf("heartbeat ack after %s, want at least the injected %s", ackLatency, redisLatency)
	}
}

func mustMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}
