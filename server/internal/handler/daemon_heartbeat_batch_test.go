package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func decodeHeartbeatBatch(t *testing.T, body []byte) protocol.DaemonHeartbeatBatchResponse {
	t.Helper()
	var resp protocol.DaemonHeartbeatBatchResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode batch heartbeat response: %v (%s)", err, body)
	}
	return resp
}

// TestDaemonHeartbeatBatch_AnswersEachRuntime covers the batch form of the
// HTTP heartbeat (MUL-11328): one request beats every runtime the caller may
// act for, and a missing, foreign or refused runtime only affects its own
// entry. Each runtime is authorized on its own (MUL-8154).
func TestDaemonHeartbeatBatch_AnswersEachRuntime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	online := createRuntimeLocalSkillTestRuntime(t, testUserID)
	offline := createRuntimeLocalSkillTestRuntime(t, testUserID)
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET status = 'offline', last_seen_at = now() - interval '1 hour' WHERE id = $1`, offline); err != nil {
		t.Fatalf("mark runtime offline: %v", err)
	}
	// Another member's runtime in the same workspace: the binding check
	// refuses it, and the answer must not tell it apart from a missing row.
	otherMember := createRuntimeLocalSkillTestMember(t, "member")
	othersRuntime := createRuntimeLocalSkillTestRuntime(t, otherMember)
	missing := uuid.NewString()
	// The caller's own runtime in a workspace the caller is not a member of.
	foreignWorkspace := dbfx.Insert(t, "workspace", testutil.Cols{
		"name":         "Heartbeat Batch Foreign",
		"slug":         "heartbeat-batch-" + uuid.NewString(),
		"description":  "",
		"issue_prefix": "HBF",
	})
	foreignRuntime := dbfx.Runtime(t, "Heartbeat Batch Foreign Runtime", testutil.Cols{"workspace_id": foreignWorkspace})

	models, err := testHandler.ModelListStore.Create(ctx, online)
	if err != nil {
		t.Fatalf("queue model list request: %v", err)
	}

	sentOnline := strings.ToUpper(online)
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/heartbeat", map[string]any{
		"runtime_ids": []string{sentOnline, offline, othersRuntime, missing, foreignRuntime, online},
		"reason":      protocol.HeartbeatReasonWSDisconnected,
	})
	w := testutil.Call(t, testHandler.DaemonHeartbeat, req).Want(http.StatusOK)
	resp := decodeHeartbeatBatch(t, w.Body.Bytes())

	if resp.NextHeartbeatMs != daemonHTTPHeartbeatInterval.Milliseconds() {
		t.Fatalf("next_heartbeat_ms = %d, want %d", resp.NextHeartbeatMs, daemonHTTPHeartbeatInterval.Milliseconds())
	}
	// One entry per distinct runtime, in request order, under the id as sent.
	want := []struct {
		id     string
		status string
		gone   bool
	}{
		{sentOnline, "ok", false},
		{offline, "ok", false},
		{othersRuntime, protocol.HeartbeatStatusRuntimeGone, true},
		{missing, protocol.HeartbeatStatusRuntimeGone, true},
		{foreignRuntime, protocol.HeartbeatStatusDenied, false},
	}
	if len(resp.Runtimes) != len(want) {
		t.Fatalf("runtimes = %+v, want %d entries", resp.Runtimes, len(want))
	}
	for i, w := range want {
		got := resp.Runtimes[i]
		if got.RuntimeID != w.id || got.Status != w.status || got.RuntimeGone != w.gone {
			t.Fatalf("entry %d = {%s %s gone=%v}, want {%s %s gone=%v}", i, got.RuntimeID, got.Status, got.RuntimeGone, w.id, w.status, w.gone)
		}
	}
	if got := resp.Runtimes[0].PendingModelList; got == nil || got.ID != models.ID {
		t.Fatalf("pending_model_list = %+v, want %s", got, models.ID)
	}
	if resp.Runtimes[1].PendingModelList != nil {
		t.Fatalf("pending work leaked to another runtime: %+v", resp.Runtimes[1])
	}

	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_runtime WHERE id = $1`, offline).Scan(&status); err != nil {
		t.Fatalf("read runtime status: %v", err)
	}
	if status != "online" {
		t.Fatalf("offline runtime status after batch heartbeat = %q, want online", status)
	}
	for _, id := range []string{othersRuntime, foreignRuntime} {
		if err := testPool.QueryRow(ctx, `SELECT status FROM agent_runtime WHERE id = $1`, id).Scan(&status); err != nil {
			t.Fatalf("read runtime status: %v", err)
		}
		if status != "online" {
			t.Fatalf("runtime %s status = %q; a refused runtime must be left alone", id, status)
		}
	}
}

// TestDaemonHeartbeatBatch_DaemonTokenBindsEachRuntime checks the daemon
// token rule per entry: a runtime belonging to another daemon in the same
// workspace is answered as gone, while the token's own runtime beats.
func TestDaemonHeartbeatBatch_DaemonTokenBindsEachRuntime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	mine := createRuntimeLocalSkillTestRuntime(t, testUserID)
	peer := createRuntimeLocalSkillTestRuntime(t, testUserID)
	daemonID := "heartbeat-batch-" + uuid.NewString()
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET daemon_id = $2 WHERE id = $1`, mine, daemonID); err != nil {
		t.Fatalf("bind runtime to daemon: %v", err)
	}

	req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/heartbeat", map[string]any{
		"runtime_ids": []string{mine, peer},
	}, testWorkspaceID, daemonID)
	w := testutil.Call(t, testHandler.DaemonHeartbeat, req).Want(http.StatusOK)
	resp := decodeHeartbeatBatch(t, w.Body.Bytes())
	if len(resp.Runtimes) != 2 {
		t.Fatalf("runtimes = %+v, want 2 entries", resp.Runtimes)
	}
	if got := resp.Runtimes[0]; got.RuntimeID != mine || got.Status != "ok" {
		t.Fatalf("own runtime entry = %+v, want ok", got)
	}
	if got := resp.Runtimes[1]; got.RuntimeID != peer || !got.RuntimeGone {
		t.Fatalf("peer daemon's runtime entry = %+v, want runtime_gone", got)
	}
}

func TestDaemonHeartbeatBatch_RejectsMalformedBatch(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	tooMany := make([]string, protocol.DaemonHeartbeatMaxBatchRuntimes+1)
	for i := range tooMany {
		tooMany[i] = uuid.NewString()
	}
	for name, ids := range map[string][]string{
		"too many":  tooMany,
		"malformed": {uuid.NewString(), "not-a-uuid"},
	} {
		t.Run(name, func(t *testing.T) {
			req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/heartbeat", map[string]any{"runtime_ids": ids})
			testutil.Call(t, testHandler.DaemonHeartbeat, req).Want(http.StatusBadRequest)
		})
	}
}

// TestDaemonHTTPHeartbeatBatch_OneRedisRoundTrip pins the batch cost on Redis:
// every runtime's liveness write and pending-work probes share one pipeline.
func TestDaemonHTTPHeartbeatBatch_OneRedisRoundTrip(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	rdb := newRedisTestClient(t)
	recorder := &redisRoundTripRecorder{}
	rdb.AddHook(recorder)

	ids := []string{
		createRuntimeLocalSkillTestRuntime(t, testUserID),
		createRuntimeLocalSkillTestRuntime(t, testUserID),
		createRuntimeLocalSkillTestRuntime(t, testUserID),
	}

	h := *testHandler
	stores := newRedisHeartbeatHandler(rdb, &recordingHeartbeatScheduler{})
	h.LivenessStore = stores.LivenessStore
	h.UpdateStore = stores.UpdateStore
	h.ModelListStore = stores.ModelListStore
	h.LocalSkillListStore = stores.LocalSkillListStore
	h.LocalSkillImportStore = stores.LocalSkillImportStore
	h.HeartbeatScheduler = stores.HeartbeatScheduler

	recorder.reset()
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/heartbeat", map[string]any{"runtime_ids": ids})
	w := testutil.Call(t, h.DaemonHeartbeat, req).Want(http.StatusOK)
	for _, entry := range decodeHeartbeatBatch(t, w.Body.Bytes()).Runtimes {
		if entry.Status != "ok" {
			t.Fatalf("entry = %+v, want ok", entry)
		}
	}

	singles, pipelines := recorder.snapshot()
	if len(singles) != 0 || len(pipelines) != 1 {
		t.Fatalf("Redis round trips: standalone=%v pipelines=%v, want exactly one pipeline", singles, pipelines)
	}
	if got, want := strings.Join(pipelines[0], ","), strings.Repeat("set,zcard,zcard,zcard,zcard,", len(ids)-1)+"set,zcard,zcard,zcard,zcard"; got != want {
		t.Fatalf("pipelined commands = %s, want %s", got, want)
	}
}
