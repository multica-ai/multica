package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func rpcTaskCheck(t *testing.T, identity daemonws.ClientIdentity, taskIDs ...string) map[string]protocol.TaskCheckResult {
	t.Helper()
	body, _ := json.Marshal(protocol.TaskCheckRequest{TaskIDs: taskIDs})
	status, raw, err := testHandler.DaemonRPCHandler(t.Context(), identity, "tasks.check", body)
	if err != nil || status != http.StatusOK {
		t.Fatalf("tasks.check: status=%d err=%v body=%s", status, err, raw)
	}
	var resp protocol.TaskCheckResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode tasks.check: %v", err)
	}
	got := map[string]protocol.TaskCheckResult{}
	for _, task := range resp.Tasks {
		got[task.TaskID] = task
	}
	return got
}

func TestDaemonRPCTaskCheck_ReportsStatusAndPendingSupplements(t *testing.T) {
	quiet := newSupplementFixture(t, "codex", "running", true)
	steered := newSupplementFixture(t, "claude", "running", true)
	supplementRequest(t, steered, uuid.NewString(), "one more thing").Want(http.StatusCreated)
	chatSession, chatTask, _ := newChatSupplementFixture(t, true)
	if sent := sendChatGuidance(t, chatSession, map[string]any{"steer": true, "content": "switch branches"}); !sent.Steered {
		t.Fatalf("guidance was not steered: %+v", sent)
	}
	// A finished task has nothing to claim, even if a row was left behind.
	finished := newSupplementFixture(t, "grok", "cancelled", true)
	insertUnsignalledSupplement(t, finished, "too late")
	deleted := uuid.NewString()

	owner := daemonws.ClientIdentity{UserID: testUserID}
	got := rpcTaskCheck(t, owner, quiet.taskID, steered.taskID, chatTask, finished.taskID, deleted)
	want := map[string]protocol.TaskCheckResult{
		quiet.taskID:    {TaskID: quiet.taskID, Status: "running"},
		steered.taskID:  {TaskID: steered.taskID, Status: "running", SupplementPending: true},
		chatTask:        {TaskID: chatTask, Status: "running", SupplementPending: true},
		finished.taskID: {TaskID: finished.taskID, Status: "cancelled"},
	}
	if len(got) != len(want) {
		t.Fatalf("tasks.check = %+v, want %+v", got, want)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("task %s = %+v, want %+v", id, got[id], w)
		}
	}

	// Claiming the message clears the flag.
	if claimed := claimSupplement(t, ownerClaimRequest(steered.taskID, map[string]any{})); len(claimed) == 0 {
		t.Fatal("the pending supplement was not claimable")
	}
	if after := rpcTaskCheck(t, owner, steered.taskID); after[steered.taskID].SupplementPending {
		t.Fatalf("claimed supplement still pending: %+v", after)
	}
}

// tasks.check shows a caller exactly the tasks GetTaskStatus shows it.
func TestDaemonRPCTaskCheck_AuthorizesLikeGetTaskStatus(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	const daemonID = "task-check-daemon"
	newTask := func(name string, runtime testutil.Cols) string {
		runtime["provider"] = "task-check-" + name // unique per daemon
		runtimeID := dbfx.Runtime(t, "task-check-"+name, runtime)
		agentID := dbfx.Agent(t, "Task check "+name, runtimeID)
		return dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": dbfx.Issue(t, "task check "+name), "status": "running"})
	}
	mine := newTask("mine", testutil.Cols{"daemon_id": daemonID})
	othersRuntime := newTask("others", testutil.Cols{"daemon_id": "another-daemon", "owner_id": dbfx.User(t, "Task check stranger", "task-check-"+uuid.NewString()+"@multica.test")})
	unbound := newTask("unbound", testutil.Cols{"daemon_id": daemonID})
	dbfx.Exec(t, `UPDATE agent_task_queue SET runtime_id = NULL, status = 'cancelled', completed_at = now() WHERE id = $1`, unbound)
	tasks := []string{mine, othersRuntime, unbound, uuid.NewString()}

	owner := newOwnerDaemonRequest(http.MethodGet, "/status", nil)
	stranger := newOwnerDaemonRequest(http.MethodGet, "/status", nil)
	stranger.Header.Set("X-User-ID", uuid.NewString())
	for name, tc := range map[string]struct {
		identity daemonws.ClientIdentity
		request  *http.Request
		want     []string
	}{
		"runtime owner": {
			identity: daemonws.ClientIdentity{UserID: testUserID},
			request:  owner,
			want:     []string{mine, unbound},
		},
		"non-member": {
			identity: daemonws.ClientIdentity{UserID: stranger.Header.Get("X-User-ID")},
			request:  stranger,
		},
		"PAT bound to another workspace": {
			identity: daemonws.ClientIdentity{UserID: testUserID, PersonalAccessToken: &daemonws.PersonalAccessToken{TokenPrefix: "mul_test", WorkspaceID: boundPATWorkspaceID}},
			request:  withBoundPAT(newOwnerDaemonRequest(http.MethodGet, "/status", nil), boundPATWorkspaceID),
		},
		"daemon token": {
			identity: daemonws.ClientIdentity{DaemonID: daemonID, WorkspaceID: testWorkspaceID, DaemonTokenOwnerID: testUserID},
			request:  newDaemonTokenRequest(http.MethodGet, "/status", nil, testWorkspaceID, daemonID),
			want:     []string{mine, unbound},
		},
		"daemon token of another workspace": {
			identity: daemonws.ClientIdentity{DaemonID: daemonID, WorkspaceID: boundPATWorkspaceID, DaemonTokenOwnerID: testUserID},
			request:  newDaemonTokenRequest(http.MethodGet, "/status", nil, boundPATWorkspaceID, daemonID),
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := rpcTaskCheck(t, tc.identity, tasks...)
			for _, taskID := range tasks {
				_, visible := got[taskID]
				if want := slices.Contains(tc.want, taskID); visible != want {
					t.Errorf("tasks.check shows task %s = %v, want %v", taskID, visible, want)
				}
				w := httptest.NewRecorder()
				testHandler.GetTaskStatus(w, withURLParam(tc.request.Clone(tc.request.Context()), "taskId", taskID))
				if (w.Code == http.StatusOK) != visible {
					t.Errorf("task %s: tasks.check visible=%v, GetTaskStatus answered %d", taskID, visible, w.Code)
				}
			}
		})
	}
}

func TestDaemonRPCTaskCheck_RejectsBadRequests(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	tooMany, _ := json.Marshal(protocol.TaskCheckRequest{TaskIDs: strings.Split(strings.Repeat(uuid.NewString()+",", protocol.MaxTaskCheckIDs)+uuid.NewString(), ",")})
	for name, body := range map[string]json.RawMessage{
		"no body":         nil,
		"malformed ID":    json.RawMessage(`{"task_ids":["not-a-uuid"]}`),
		"too many tasks":  tooMany,
		"wrong JSON type": json.RawMessage(`{"task_ids":"x"}`),
	} {
		status, _, err := testHandler.DaemonRPCHandler(context.Background(), daemonws.ClientIdentity{UserID: testUserID}, "tasks.check", body)
		if status != http.StatusBadRequest || err == nil {
			t.Errorf("%s: status=%d err=%v, want 400 + error", name, status, err)
		}
	}
}

// Without the capability in the ack, daemons never send tasks.check.
func TestHeartbeatAckAdvertisesTaskCheck(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ack, _, err := testHandler.processHeartbeat(t.Context(), dbfx.Runtime(t, "task-check-heartbeat", nil), protocol.DaemonHeartbeatRequestPayload{}, nil)
	if err != nil || !slices.Contains(ack.ServerCapabilities, protocol.DaemonCapabilityTaskCheckV1) {
		t.Fatalf("ack = %+v err = %v, want capability %s", ack, err, protocol.DaemonCapabilityTaskCheckV1)
	}
}
