package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestRuntimeRestart(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			h := *testHandler
			h.Restarts = NewRestartStore(nil)
			if backend == "redis" {
				rdb := newRedisTestClient(t)
				h.Restarts = NewRestartStore(rdb)
				stores := newRedisHeartbeatHandler(rdb, &recordingHeartbeatScheduler{})
				h.LivenessStore, h.UpdateStore = stores.LivenessStore, stores.UpdateStore
				h.ModelListStore, h.LocalSkillListStore = stores.ModelListStore, stores.LocalSkillListStore
				h.LocalSkillImportStore, h.HeartbeatScheduler = stores.LocalSkillImportStore, stores.HeartbeatScheduler
			}
			id, owner, other := runtimeVisibilityFixture(t)
			promoteRuntimeTestMemberToAdmin(t, other)
			boot := protocol.RestartInstance{ID: randomID(), Profile: "work", PID: 42, ActiveTasks: 2}
			post := map[string]string{"instance_id": boot.ID}
			call := func(handler http.HandlerFunc, user, method, op, actor string, body any, want int) string {
				t.Helper()
				r := withURLParams(newRequestAs(user, method, "/api/runtimes/"+id+"/restart", body), "runtimeId", id, "restartId", op)
				if actor != "" {
					r.Header.Set("X-Actor-Source", actor)
				}
				w := httptest.NewRecorder()
				handler(w, r)
				if w.Code != want {
					t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
				}
				return w.Body.String()
			}
			call(h.RuntimeRestart, owner, "POST", "", "", post, 403) // cloud
			daemonID := randomID()
			if _, err := testPool.Exec(t.Context(), `UPDATE agent_runtime SET visibility='public', daemon_id=$1, runtime_mode='local',metadata='{"launched_by":"desktop"}' WHERE id=$2`, daemonID, id); err != nil {
				t.Fatal(err)
			}
			call(h.RuntimeRestart, owner, "POST", "", "", post, 403)
			if _, err := testPool.Exec(t.Context(), `UPDATE agent_runtime SET metadata='{}' WHERE id=$1`, id); err != nil {
				t.Fatal(err)
			}
			call(h.RuntimeRestart, other, "POST", "", "", post, 403)
			for _, actor := range []string{"task_token", "mcp"} {
				call(h.RuntimeRestart, owner, "POST", "", actor, post, 403)
			}
			call(h.RuntimeRestart, owner, "POST", "", "", post, 409) // no live boot
			call(h.RuntimeRestart, owner, "POST", "", "", map[string]string{"instance_id": boot.ID, "command": "ignored"}, 400)

			beat := func(inst *protocol.RestartInstance) *protocol.PendingRestart {
				t.Helper()
				raw := call(h.DaemonHeartbeat, owner, "POST", "", "", protocol.DaemonHeartbeatRequestPayload{RuntimeID: id, RestartInstance: inst}, 200)
				var ack protocol.DaemonHeartbeatAckPayload
				if err := json.Unmarshal([]byte(raw), &ack); err != nil {
					t.Fatal(err)
				}
				return ack.PendingRestart
			}
			if beat(&boot) != nil {
				t.Fatal("unsolicited offer")
			}
			snapshot := func(method, op string) restartSnapshot {
				t.Helper()
				var s restartSnapshot
				if err := json.Unmarshal([]byte(call(h.RuntimeRestart, owner, method, op, "", post, 200)), &s); err != nil {
					t.Fatal(err)
				}
				return s
			}
			s := snapshot("POST", "")
			if s.Instance == nil || s.Instance.ActiveTasks != 2 || s.Operation == nil || s.Operation.Status != "queued" {
				t.Fatalf("snapshot %+v", s)
			}
			call(h.RuntimeRestart, owner, "POST", "", "", post, 409)
			call(h.InitiateUpdate, owner, "POST", "", "", map[string]string{"target_version": "0.1.0"}, 409)
			if offer := beat(&boot); offer == nil || offer.ID != s.Operation.ID || offer.OwnerID != owner {
				t.Fatalf("missing offer %+v", offer)
			}
			op := s.Operation.ID
			if snapshot("POST", op).Operation.Status != "cancelled" || beat(&boot) != nil {
				t.Fatal("cancel did not withdraw")
			}
			report := protocol.RestartReport{Status: "restarting", Instance: boot}
			report.Instance.ActiveTasks = 0
			call(h.ReportRestart, owner, "POST", op, "", report, 409)
			call(h.RuntimeRestart, owner, "POST", "", "", post, 409) // stale click
			post["previous_id"] = op
			op = snapshot("POST", "").Operation.ID
			ws, ok := h.buildDaemonWebSocketIdentity(httptest.NewRecorder(), newRequestAs(owner, "GET", "/", nil), []string{id}, owner)
			if !ok {
				t.Fatal("no websocket identity")
			}
			ack, err := h.HandleDaemonWSHeartbeat(t.Context(), ws, id, protocol.DaemonHeartbeatRequestPayload{RuntimeID: id, RestartInstance: &boot})
			if err != nil || ack.PendingRestart == nil || ack.PendingRestart.ID != op {
				t.Fatalf("ws offer %v %v", ack, err)
			}
			raw := call(h.DaemonHeartbeat, owner, "POST", "", "", protocol.DaemonHeartbeatBatchRequest{RuntimeIDs: []string{id}, RestartInstance: &boot}, 200)
			if !strings.Contains(raw, op) {
				t.Fatalf("batch offer %s", raw)
			}
			call(h.ReportRestart, other, "POST", op, "", report, 404)
			call(h.ReportRestart, owner, "POST", op, "mcp", report, 403)
			var grant protocol.RestartGrant
			if err := json.Unmarshal([]byte(call(h.ReportRestart, owner, "POST", op, "", report, 200)), &grant); err != nil || grant.Receipt == "" {
				t.Fatal("no receipt")
			}
			call(h.ReportRestart, owner, "POST", op, "", report, 409)
			call(h.RuntimeRestart, owner, "POST", op, "", nil, 409)
			if beat(&boot) != nil || strings.Contains(call(h.RuntimeRestart, owner, "GET", "", "", nil, 200), grant.Receipt) {
				t.Fatal("reoffered or leaked receipt")
			}
			report.Status = "completed"
			report.Receipt = grant.Receipt
			report.Registration = &protocol.RestartRegistration{Registered: 1, Failed: []string{"custom"}, Fallback: []string{"wrapper"}}
			call(h.ReportRestart, owner, "POST", op, "", report, 409) // old boot
			report.Instance.ID = randomID()
			report.Instance.PID++
			beat(&report.Instance)
			if snapshot("GET", "").Operation.Status != "restarting" {
				t.Fatal("heartbeat confirmed success")
			}
			report.Receipt = randomID()
			call(h.ReportRestart, owner, "POST", op, "", report, 409)
			report.Receipt = grant.Receipt
			call(h.ReportRestart, owner, "POST", op, "", report, 200)
			done := snapshot("GET", "")
			if done.Ambiguous || done.Operation.Status != "completed" || done.Operation.Registration.Fallback[0] != "wrapper" || done.Operation.Successor.ID != report.Instance.ID {
				t.Fatalf("receipt %+v", done)
			}
			post["instance_id"] = report.Instance.ID
			post["previous_id"] = op
			// An update blocks a new request even if this process is idle.
			var update UpdateRequest
			raw = call(h.InitiateUpdate, owner, "POST", "", "", map[string]string{"target_version": "0.1.0"}, http.StatusOK)
			if err := json.Unmarshal([]byte(raw), &update); err != nil {
				t.Fatal(err)
			}
			call(h.RuntimeRestart, owner, "POST", "", "", post, 409)
			if _, err := h.UpdateStore.Transition(t.Context(), update.ID, finishUpdate(UpdateCompleted, "done", "")); err != nil {
				t.Fatal(err)
			}
			beat(nil) // another (legacy) daemon cannot be disambiguated
			beat(&report.Instance)
			if !snapshot("GET", "").Ambiguous {
				t.Fatal("ignored competing lease")
			}
			call(h.RuntimeRestart, owner, "POST", "", "", post, 409)
		})
	}
}

func TestRestartHeartbeatSharesRedisRound(t *testing.T) {
	rdb := newRedisTestClient(t)
	recorder := &redisRoundTripRecorder{}
	rdb.AddHook(recorder)
	h := newRedisHeartbeatHandler(rdb, &recordingHeartbeatScheduler{})
	h.Restarts = NewRestartStore(rdb)
	rid := uuid.NewString()
	identity := freshOnlineLeaseIdentity(rid)
	key := restartMachineKey("workspace", "owner", rid)
	identity.RuntimeLeases[rid].MachineKey = key
	boot := &protocol.RestartInstance{ID: randomID(), PID: 42}

	recorder.reset()
	_, err := h.HandleDaemonWSHeartbeat(t.Context(), identity, rid, protocol.DaemonHeartbeatRequestPayload{RuntimeID: rid, RestartInstance: boot})
	if err != nil {
		t.Fatal(err)
	}
	if singles, pipelines := recorder.snapshot(); len(singles) != 0 || len(pipelines) != 1 {
		t.Fatalf("restart heartbeat took extra round trips: %v %v", singles, pipelines)
	}
	snap, _, err := h.Restarts.access(t.Context(), key, nil)
	if err != nil || snap.Instance == nil || snap.Instance.ID != boot.ID {
		t.Fatalf("lease not recorded: %+v %v", snap, err)
	}
}

func TestRestartExpiryAndIsolation(t *testing.T) {
	ctx := t.Context()
	store := NewRestartStore(nil)
	key := restartMachineKey("workspace", "user", "machine")
	boot := protocol.RestartInstance{ID: randomID(), PID: 42}
	store.heartbeat(ctx, newRestartBeat(key, &boot), "rt", nil)
	for _, scope := range []string{restartMachineKey("other", "user", "machine"), restartMachineKey("workspace", "other", "machine")} {
		if s, _, err := store.access(ctx, scope, nil); err != nil || s.Instance != nil {
			t.Fatal("instance crossed authorization boundary")
		}
	}
	rec := restartRecord{Op: restartOperation{ID: "test", RuntimeID: "rt", Source: boot, Status: "queued", UpdatedAt: time.Now().Add(-restartQueueTTL)}}
	data, _ := json.Marshal(rec)
	store.entries[key].raw = string(data)
	store.entries[key].opUntil = time.Now().Add(time.Minute)
	if store.heartbeat(ctx, newRestartBeat(key, &boot), "rt", nil) != nil {
		t.Fatal("expired offer")
	}
	_, _, err := store.access(ctx, key, restartTransition("rt", "test", protocol.RestartReport{Status: "restarting", Instance: boot}))
	if !errors.Is(err, errRestartConflict) {
		t.Errorf("expired grant: %v", err)
	}
	rec.Op.UpdatedAt = time.Now()
	data, _ = json.Marshal(rec)
	store.entries[key].raw = string(data)
	// A competing boot can appear after the owner confirmed the request.
	other := protocol.RestartInstance{ID: randomID(), PID: 43}
	store.heartbeat(ctx, newRestartBeat(key, &other), "rt", nil)
	_, _, err = store.access(ctx, key, restartTransition("rt", "test", protocol.RestartReport{Status: "restarting", Instance: boot}))
	if !errors.Is(err, errRestartConflict) {
		t.Fatal("granted an ambiguous restart")
	}
	rec.Op.Status = "restarting"
	rec.Receipt = randomID()
	rec.Op.UpdatedAt = time.Now().Add(-restartReceiptTTL)
	data, _ = json.Marshal(rec)
	store.entries[key].raw = string(data)
	snap, _, err := store.access(ctx, key, restartTransition("rt", "test", protocol.RestartReport{
		Status: "completed", Instance: other, Receipt: rec.Receipt, Registration: &protocol.RestartRegistration{},
	}))
	if !errors.Is(err, errRestartConflict) || snap.Operation.Status != "unconfirmed" {
		t.Fatal("late receipt confirmed success")
	}
}
