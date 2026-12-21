package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func oneShotRuntime(t *testing.T) string {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	return dbfx.Runtime(t, "One-shot runtime", testutil.Cols{
		"daemon_id":    testutil.Raw("'oneshot-' || gen_random_uuid()::text"),
		"runtime_mode": "local",
		"provider":     "codex",
		"status":       "online",
	})
}

func submitOneShot(t *testing.T, input service.OneShotRunInput) string {
	t.Helper()
	var resp struct {
		TaskID  string `json:"task_id"`
		LogsURI string `json:"logs_uri"`
	}
	testutil.Call(t, testHandler.CreateOneShotTask, newRequest("POST", "/api/tasks/oneshot", input)).Want(http.StatusAccepted).JSON(&resp)
	if resp.TaskID == "" || !strings.HasSuffix(resp.LogsURI, "/runs/"+resp.TaskID) {
		t.Fatalf("invalid accepted response: %+v", resp)
	}
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(resp.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, "DELETE FROM agent WHERE id = $1", task.AgentID)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE id = $1", resp.TaskID)
	return resp.TaskID
}

func TestOneShotSubmissionClaimAndCompletion(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	skillID := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": testWorkspaceID, "name": "one-shot-review", "content": "Review the patch."})
	prompt := "<request>\r\nReview the patch.\r\n</request>\n"
	id := submitOneShot(t, service.OneShotRunInput{RuntimeID: runtimeID, ModelID: "gpt-6.2-sol", Effort: "high", Skills: []string{skillID}, SystemPrompt: []string{"You are a reviewer."}, UserPrompt: prompt})
	queued, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	if queued.Status != "queued" || queued.IssueID.Valid || queued.ChatSessionID.Valid || queued.AutopilotRunID.Valid || queued.MaxAttempts != 1 || !queued.ForceFreshSession {
		t.Fatalf("unexpected queued task: %+v", queued)
	}
	carrier, err := testHandler.Queries.GetAgent(t.Context(), queued.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	if carrier.Kind != "system" || uuidToString(carrier.OwnerID) != testUserID {
		t.Fatalf("incorrect execution carrier: %+v", carrier)
	}
	testutil.Call(t, testHandler.UpdateAgent, withURLParam(newRequest("PUT", "/api/agents/"+uuidToString(carrier.ID), map[string]string{"model": "other"}), "id", uuidToString(carrier.ID))).Want(http.StatusNotFound)
	var listed []AgentResponse
	testutil.Call(t, testHandler.ListAgents, newRequest("GET", "/api/agents", nil)).Want(200).JSON(&listed)
	for _, a := range listed {
		if a.ID == uuidToString(carrier.ID) {
			t.Fatal("one-shot carrier leaked into agent catalog")
		}
	}

	req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/claim", nil), "runtimeId", runtimeID)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityOneShotRunsV1)
	var claimed struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(200).JSON(&claimed)
	if claimed.Task == nil || claimed.Task.ID != id || claimed.Task.OneShotPrompt != prompt || claimed.Task.Agent.Model != "gpt-6.2-sol" || claimed.Task.Agent.ThinkingLevel != "high" || claimed.Task.Agent.Instructions != "You are a reviewer." {
		t.Fatalf("claim lost run input: %+v", claimed.Task)
	}
	found := false
	for _, skill := range claimed.Task.Agent.Skills {
		found = found || skill.ID == skillID
	}
	for _, skill := range claimed.Task.Agent.SkillRefs {
		found = found || skill.ID == skillID
	}
	if !found {
		t.Fatal("claim lost selected skill")
	}

	testutil.Call(t, testHandler.StartTask, daemonTaskRequest(t, "/start", id, map[string]any{})).Want(200)
	dbfx.Exec(t, `UPDATE agent SET tool_details_visibility = 'restricted' WHERE id = $1`, queued.AgentID)
	var messageMu sync.Mutex
	var toolEvent events.Event
	testHandler.Bus.Subscribe(protocol.EventTaskMessage, func(e events.Event) {
		if e.TaskID != id {
			return
		}
		payload, ok := e.Payload.(protocol.TaskMessagePayload)
		if ok && payload.Type == "tool_use" {
			messageMu.Lock()
			toolEvent = e
			messageMu.Unlock()
		}
	})
	// Hold the read replica just before the last batch. The one-shot page
	// stops polling after fetching the transcript of a completed run.
	replica, err := testPool.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Rollback(context.Background())
	if _, err := replica.Exec(t.Context(), "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.ReportTaskMessages, daemonTaskRequest(t, "/messages", id, TaskMessageBatchRequest{Messages: []TaskMessageRequest{
		{Seq: 1, Type: "text", Content: "Reviewing patch."},
		{Seq: 2, Type: "tool_use", Tool: "Read", Input: map[string]any{"path": "fixture.txt"}},
	}})).Want(200)
	messageMu.Lock()
	receivedToolEvent := toolEvent
	messageMu.Unlock()
	if receivedToolEvent.MemberPrivateUserID != testUserID || !receivedToolEvent.ToolDetailsRestricted || !receivedToolEvent.ToolDetailReaders[testUserID] {
		t.Fatalf("one-shot message lost owner privacy or tool audience: %+v", receivedToolEvent)
	}

	var delivered events.Event
	testHandler.Bus.Subscribe(protocol.EventTaskCompleted, func(e events.Event) {
		if e.TaskID == id {
			delivered = e
		}
	})
	testutil.Call(t, testHandler.CompleteTask, daemonTaskRequest(t, "/complete", id, TaskCompleteRequest{Output: "Reviewed."})).Want(200)

	if delivered.MemberPrivateUserID != testUserID {
		t.Fatalf("result event is not private to submitter: %+v", delivered)
	}
	var result OneShotRunResponse
	testutil.Call(t, testHandler.GetOneShotRun, withChatTestWorkspaceCtx(t, withURLParam(newRequest("GET", "/api/tasks/oneshot/"+id, nil), "taskId", id))).Want(200).JSON(&result)
	if result.Task.Kind != "oneshot" || result.Task.Status != "completed" || result.Input.UserPrompt != prompt {
		t.Fatalf("run readback = %+v", result)
	}
	if output, ok := result.Task.Result.(map[string]any); !ok || output["output"] != "Reviewed." {
		t.Fatalf("completed run lost result: %+v", result.Task.Result)
	}

	h := *testHandler
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	var messages []protocol.TaskMessagePayload
	read := withChatTestWorkspaceCtx(t, withURLParam(newRequest("GET", "/api/tasks/"+id+"/messages", nil), "taskId", id))
	testutil.Call(t, h.ListTaskMessagesByUser, read).Want(http.StatusOK).JSON(&messages)
	if len(messages) != 2 || messages[1].Seq != 2 {
		t.Fatalf("final one-shot read returned %d messages, want both messages despite replica lag", len(messages))
	}
}

func TestOneShotRunSurvivesRuntimeRemoval(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	id := submitOneShot(t, service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "Review"})
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", id)
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	q := testHandler.Queries.WithTx(tx)
	if _, err := service.TeardownRuntime(t.Context(), q, parseUUID(runtimeID), service.RuntimeTeardownOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteAgentRuntime(t.Context(), q, parseUUID(runtimeID)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	var run OneShotRunResponse
	read := withChatTestWorkspaceCtx(t, withURLParam(newRequest("GET", "/api/tasks/oneshot/"+id, nil), "taskId", id))
	testutil.Call(t, testHandler.GetOneShotRun, read).Want(http.StatusOK).JSON(&run)
	if run.Task.Status != "completed" || run.Input.RuntimeID != runtimeID {
		t.Fatalf("unexpected run after runtime removal: %+v", run)
	}
}

func TestOneShotRejectsUnsupportedCloudRuntime(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	dbfx.Exec(t, `UPDATE agent_runtime SET provider='qoder_cloud', runtime_mode='cloud' WHERE id=$1`, runtimeID)
	// Clean up even when the regression control wrongly accepts the run.
	dbfx.Cleanup(t, `DELETE FROM agent WHERE runtime_id=$1 AND system_key LIKE 'oneshot:%'`, runtimeID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE runtime_id=$1 AND context->>'type'='oneshot'`, runtimeID)
	response := httptest.NewRecorder()
	testHandler.CreateOneShotTask(response, newRequest("POST", "/api/tasks/oneshot", service.OneShotRunInput{
		RuntimeID: runtimeID, UserPrompt: "Review the patch.",
	}))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unsupported runtime response = %d %s, want 400", response.Code, response.Body.String())
	}
	var problem map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem["error"] != "Qoder Cloud Agents does not support one-shot runs" {
		t.Fatalf("unexpected rejection: %+v", problem)
	}
	if count := dbfx.Count(t, `SELECT count(*) FROM agent WHERE runtime_id=$1 AND system_key LIKE 'oneshot:%'`, runtimeID); count != 0 {
		t.Fatalf("unsupported runtime left %d execution carriers", count)
	}
	if count := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE runtime_id=$1 AND context->>'type'='oneshot'`, runtimeID); count != 0 {
		t.Fatalf("unsupported runtime left %d queued runs", count)
	}
}

func TestOneShotRejectsUnauthorizedAndInvalidSubmission(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	base := service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "Review the patch."}
	for _, tc := range []struct {
		name    string
		prepare func()
		input   service.OneShotRunInput
		want    int
	}{
		{"bad skill", func() {}, service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "review", Skills: []string{"not-a-uuid"}}, 400},
		{"missing skill", func() {}, service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "review", Skills: []string{"33333333-3333-4333-8333-333333333333"}}, 404},
		{"NUL prompt", func() {}, service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "review\x00"}, 400},
		{"empty prompt", func() {}, service.OneShotRunInput{RuntimeID: runtimeID}, 400},
		{"offline runtime", func() { dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, runtimeID) }, base, 409},
		{"private runtime", func() {
			dbfx.Exec(t, `UPDATE agent_runtime SET status='online', owner_id=NULL, visibility='private' WHERE id=$1`, runtimeID)
		}, base, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.prepare()
			var before int64
			dbfx.QueryRow(t, `SELECT count(*) FROM agent WHERE runtime_id=$1 AND system_key LIKE 'oneshot:%'`, runtimeID).Scan(&before)
			testutil.Call(t, testHandler.CreateOneShotTask, newRequest("POST", "/api/tasks/oneshot", tc.input)).Want(tc.want)
			var after int64
			dbfx.QueryRow(t, `SELECT count(*) FROM agent WHERE runtime_id=$1 AND system_key LIKE 'oneshot:%'`, runtimeID).Scan(&after)
			if before != after {
				t.Fatal("rejected submission left an execution carrier")
			}
		})
	}
}

func TestOneShotOwnerOnlyReadAndCancel(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	id := submitOneShot(t, service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "Private request"})
	other := dbfx.User(t, "One-shot other member", "oneshot-other@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	for _, read := range []http.HandlerFunc{testHandler.GetOneShotRun, testHandler.ListTaskMessagesByUser} {
		testutil.Call(t, read, withChatTestWorkspaceCtx(t, withURLParam(newRequestAs(other, "GET", "/api/tasks/"+id, nil), "taskId", id))).Want(404)
	}
	testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, other, id)).Want(403)
	testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, testUserID, id)).Want(200)
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(id))
	if err != nil || task.Status != "cancelled" {
		t.Fatalf("cancelled task=%+v err=%v", task, err)
	}
}

func TestOneShotSharedRuntimeKeepsClaimEventsPrivate(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	dbfx.Exec(t, `UPDATE agent_runtime SET visibility='public' WHERE id=$1`, runtimeID)
	submitter := dbfx.User(t, "One-shot submitter", "oneshot-submitter@example.test")
	dbfx.Member(t, testWorkspaceID, submitter, "member")
	other := dbfx.User(t, "One-shot observer", "oneshot-observer@example.test")
	dbfx.Member(t, testWorkspaceID, other, "member")
	var accepted struct {
		TaskID string `json:"task_id"`
	}
	testutil.Call(t, testHandler.CreateOneShotTask, newRequestAs(submitter, "POST", "/api/tasks/oneshot", service.OneShotRunInput{
		RuntimeID: runtimeID, UserPrompt: "Review the patch.",
	})).Want(http.StatusAccepted).JSON(&accepted)
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(accepted.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, "DELETE FROM agent WHERE id=$1", task.AgentID)
	for _, user := range []string{testUserID, other} {
		req := withChatTestWorkspaceCtx(t, withURLParam(newRequestAs(user, "GET", "/api/tasks/oneshot/"+accepted.TaskID, nil), "taskId", accepted.TaskID))
		testutil.Call(t, testHandler.GetOneShotRun, req).Want(http.StatusNotFound)
	}

	var mu sync.Mutex
	var notifications []events.Event
	testHandler.Bus.SubscribeAll(func(e events.Event) {
		encoded, err := json.Marshal(e.Payload)
		var payload map[string]any
		if err != nil || json.Unmarshal(encoded, &payload) != nil {
			return
		}
		ours := e.TaskID == accepted.TaskID || payload["task_id"] == accepted.TaskID
		if agent, ok := payload["agent"].(map[string]any); ok {
			ours = ours || agent["id"] == uuidToString(task.AgentID)
		}
		if ours {
			mu.Lock()
			notifications = append(notifications, e)
			mu.Unlock()
		}
	})
	runtime, err := testHandler.Queries.GetAgentRuntime(t.Context(), parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	req := withURLParam(newDaemonTokenRequest("POST", "/claim", nil, testWorkspaceID, runtime.DaemonID.String), "runtimeId", runtimeID)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityOneShotRunsV1)
	var claimed struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK).JSON(&claimed)
	if claimed.Task == nil || claimed.Task.ID != accepted.TaskID {
		t.Fatalf("shared runtime did not claim the submitted run: %+v", claimed)
	}
	testutil.Call(t, testHandler.StartTask, daemonTaskRequest(t, "/start", accepted.TaskID, nil)).Want(http.StatusOK)
	testutil.Call(t, testHandler.ReportTaskUsage, daemonTaskRequest(t, "/usage", accepted.TaskID, map[string]any{
		"usage": []TaskUsagePayload{{Provider: "codex", Model: "fixture-model", InputTokens: 10, OutputTokens: 2}},
	})).Want(http.StatusOK)
	testutil.Call(t, testHandler.ReportTaskMessages, daemonTaskRequest(t, "/messages", accepted.TaskID, TaskMessageBatchRequest{Messages: []TaskMessageRequest{
		{Seq: 1, Type: "text", Content: "Private review progress."},
	}})).Want(http.StatusOK)
	testutil.Call(t, testHandler.CompleteTask, daemonTaskRequest(t, "/complete", accepted.TaskID, TaskCompleteRequest{Output: "Reviewed."})).Want(http.StatusOK)

	runtimePrivacyRequest(t, runtimeID, testUserID, map[string]any{
		"shared_with": []string{}, "expected_nonowner_agent_ids": []string{uuidToString(task.AgentID)}, "expected_task_ids": []string{},
	}).Want(http.StatusOK)
	carrier, err := testHandler.Queries.GetAgent(t.Context(), task.AgentID)
	if err != nil || carrier.RuntimeID.Valid {
		t.Fatalf("revocation did not unbind the private carrier: %+v, %v", carrier, err)
	}

	mu.Lock()
	defer mu.Unlock()
	seen := make(map[string]bool)
	for _, e := range notifications {
		if e.Type == protocol.EventAgentStatus {
			t.Error("internal execution carrier emitted an agent catalog update")
			continue
		}
		if strings.HasPrefix(e.Type, "task:") {
			seen[e.Type] = true
			if e.MemberPrivateUserID != submitter {
				t.Errorf("%s recipient = %q, want submitter", e.Type, e.MemberPrivateUserID)
			}
		}
	}
	for _, kind := range []string{protocol.EventTaskDispatch, protocol.EventTaskUsage, protocol.EventTaskMessage, protocol.EventTaskCompleted} {
		if !seen[kind] {
			t.Errorf("missing run lifecycle event %s", kind)
		}
	}
}

func TestOneShotOldDaemonDoesNotExecute(t *testing.T) {
	for _, tc := range []struct {
		name         string
		batch, mixed bool
	}{
		{name: "singular/one-shot only"},
		{name: "singular/mixed queue", mixed: true},
		{name: "batch/one-shot only", batch: true},
		{name: "batch/mixed queue", batch: true, mixed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID := oneShotRuntime(t)
			id := submitOneShot(t, service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "review"})
			var regularID string
			if tc.mixed {
				agentID := dbfx.Agent(t, "Regular agent", runtimeID, testutil.Cols{"runtime_mode": "local"})
				regularID = dbfx.Task(t, agentID, testutil.Cols{
					"runtime_id": runtimeID,
					"issue_id":   dbfx.Issue(t, "Regular issue"),
				})
				// Put the incompatible task first without relying on insertion timing.
				dbfx.Exec(t, `UPDATE agent_task_queue AS run
					SET priority = regular.priority, created_at = regular.created_at - interval '1 second'
					FROM agent_task_queue AS regular WHERE run.id = $1 AND regular.id = $2`, id, regularID)
			}

			assertOneShotPoll(t, runtimeID, tc.batch, "", regularID)
			task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(id))
			if err != nil {
				t.Fatal(err)
			}
			if task.Status != "queued" || task.DispatchedAt.Valid {
				t.Fatalf("unsupported daemon consumed one-shot: status=%s dispatched=%v", task.Status, task.DispatchedAt.Valid)
			}
			assertOneShotPoll(t, runtimeID, tc.batch, protocol.DaemonCapabilityOneShotRunsV1, id)
		})
	}
}

func assertOneShotPoll(t *testing.T, runtimeID string, batch bool, capability, wantID string) {
	t.Helper()
	var req *http.Request
	var claim http.HandlerFunc
	if batch {
		runtime, err := testHandler.Queries.GetAgentRuntime(t.Context(), parseUUID(runtimeID))
		if err != nil {
			t.Fatal(err)
		}
		req = newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/claim", map[string]any{
			"daemon_id": runtime.DaemonID.String, "runtime_ids": []string{runtimeID}, "max_tasks": 1,
		})
		claim = testHandler.ClaimTasksByRuntime
	} else {
		req = withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/claim", nil), "runtimeId", runtimeID)
		claim = testHandler.ClaimTaskByRuntime
	}
	if capability != "" {
		req.Header.Set("X-Client-Capabilities", capability)
	}
	resp := testutil.Call(t, claim, req).Want(http.StatusOK)
	if batch {
		var result batchClaimResponse
		resp.JSON(&result)
		if wantID == "" {
			if result.Tasks == nil || len(result.Tasks) != 0 {
				t.Fatal("expected an empty tasks array")
			}
		} else if len(result.Tasks) != 1 || result.Tasks[0].ID != wantID {
			t.Fatalf("expected exactly task %s in one batch poll", wantID)
		}
		return
	}
	if wantID == "" {
		if task, ok := resp.Map()["task"]; !ok || task != nil {
			t.Fatal("expected a null task")
		}
		return
	}
	var result struct {
		Task *AgentTaskResponse `json:"task"`
	}
	resp.JSON(&result)
	if result.Task == nil || result.Task.ID != wantID {
		t.Fatalf("expected task %s in one poll", wantID)
	}
}

func TestOneShotCannotBorrowMemberIdentity(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	input := service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "review"}
	req := newRequest("POST", "/api/tasks/oneshot", input)
	req.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.CreateOneShotTask, req).Want(403)
	guest := dbfx.User(t, "One-shot guest", "oneshot-guest@example.test")
	dbfx.Member(t, testWorkspaceID, guest, "guest")
	testutil.Call(t, testHandler.CreateOneShotTask, newRequestAs(guest, "POST", "/api/tasks/oneshot", input)).Want(403)
}

func TestOneShotConfigurationsAreIndependent(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	first := submitOneShot(t, service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "First", ModelID: "first-model", SystemPrompt: []string{"First system prompt"}})
	second := submitOneShot(t, service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "Second", ModelID: "second-model", SystemPrompt: []string{"Second system prompt"}})
	firstTask, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(first))
	if err != nil {
		t.Fatal(err)
	}
	secondTask, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(second))
	if err != nil {
		t.Fatal(err)
	}
	if firstTask.AgentID == secondTask.AgentID {
		t.Fatal("runs share mutable execution configuration")
	}
	for id, model := range map[string]string{first: "first-model", second: "second-model"} {
		var run OneShotRunResponse
		req := withChatTestWorkspaceCtx(t, withURLParam(newRequest("GET", "/", nil), "taskId", id))
		testutil.Call(t, testHandler.GetOneShotRun, req).Want(200).JSON(&run)
		if run.Input.ModelID != model {
			t.Fatalf("configuration overwritten: %+v", run.Input)
		}
	}
}

func TestOneShotRejectsForeignResources(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	foreignWorkspace := dbfx.Workspace(t, "Foreign one-shot", "foreign-oneshot")
	foreignRuntime := dbfx.Insert(t, "agent_runtime", testutil.Cols{"workspace_id": foreignWorkspace, "name": "Foreign Codex", "provider": "codex", "runtime_mode": "local", "status": "online"})
	foreignSkill := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": foreignWorkspace, "name": "Foreign review", "content": "Review"})
	for _, input := range []service.OneShotRunInput{
		{RuntimeID: foreignRuntime, UserPrompt: "Review"},
		{RuntimeID: runtimeID, UserPrompt: "Review", Skills: []string{foreignSkill}},
	} {
		testutil.Call(t, testHandler.CreateOneShotTask, newRequest("POST", "/api/tasks/oneshot", input)).Want(404)
	}
}

func TestOneShotCommitFailureLeavesNoPartialRun(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	h := *testHandler
	h.TxStarter = rollbackOnCommitTxStarter{pool: testPool}
	var problem map[string]string
	testutil.Call(t, h.CreateOneShotTask, newRequest("POST", "/api/tasks/oneshot", service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "Review"})).Want(500).JSON(&problem)
	if problem["error"] != "failed to commit run" {
		t.Fatalf("failure occurred before commit: %+v", problem)
	}
	if count := dbfx.Count(t, `SELECT count(*) FROM agent WHERE runtime_id=$1 AND system_key LIKE 'oneshot:%'`, runtimeID); count != 0 {
		t.Fatalf("orphan carriers: %d", count)
	}
	if count := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE runtime_id=$1`, runtimeID); count != 0 {
		t.Fatalf("orphan tasks: %d", count)
	}
}

func TestOneShotConcurrentSubmissionsKeepTheirConfiguration(t *testing.T) {
	runtimeID := oneShotRuntime(t)
	type outcome struct {
		model    string
		response *httptest.ResponseRecorder
	}
	results := make(chan outcome, 2)
	for _, model := range []string{"first-model", "second-model"} {
		go func() {
			response := httptest.NewRecorder()
			testHandler.CreateOneShotTask(response, newRequest("POST", "/api/tasks/oneshot", service.OneShotRunInput{RuntimeID: runtimeID, ModelID: model, SystemPrompt: []string{model}, UserPrompt: model}))
			results <- outcome{model: model, response: response}
		}()
	}
	// Drain both handlers before assertions can trigger fixture cleanup.
	submitted := []outcome{<-results, <-results}
	carriers := map[string]bool{}
	for _, result := range submitted {
		if result.response.Code != 202 {
			t.Fatalf("submit %s: %d %s", result.model, result.response.Code, result.response.Body.String())
		}
		var accepted struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(result.response.Body.Bytes(), &accepted); err != nil {
			t.Fatal(err)
		}
		task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(accepted.TaskID))
		if err != nil {
			t.Fatal(err)
		}
		dbfx.Cleanup(t, "DELETE FROM agent WHERE id=$1", task.AgentID)
		carrier, err := testHandler.Queries.GetAgent(t.Context(), task.AgentID)
		if err != nil {
			t.Fatal(err)
		}
		if carrier.Model.String != result.model || carrier.Instructions != result.model || task.Status != "queued" {
			t.Fatalf("configuration changed for %s: %+v", result.model, carrier)
		}
		carriers[uuidToString(carrier.ID)] = true
	}
	if len(carriers) != 2 {
		t.Fatal("concurrent jobs share an execution carrier")
	}
}
