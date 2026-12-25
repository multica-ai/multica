package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// runtimeAgentAuditRows returns the details of every security audit row for action on
// targetID in the fixture workspace, oldest first.
func runtimeAgentAuditRows(t *testing.T, action, targetID string) []map[string]any {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT details FROM security_audit_event
		WHERE workspace_id = $1 AND action = $2 AND target_id = $3
		ORDER BY id`, testWorkspaceID, action, targetID)
	if err != nil {
		t.Fatalf("query audit rows: %v", err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		var details map[string]any
		if err := json.Unmarshal(raw, &details); err != nil {
			t.Fatalf("decode details %s: %v", raw, err)
		}
		out = append(out, details)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read audit rows: %v", err)
	}
	return out
}

func wantRuntimeAgentAuditRows(t *testing.T, action, targetID string, n int) []map[string]any {
	t.Helper()
	rows := runtimeAgentAuditRows(t, action, targetID)
	if len(rows) != n {
		t.Fatalf("%s rows for %s = %d, want %d: %v", action, targetID, len(rows), n, rows)
	}
	return rows
}

func TestRuntimeAudit_RegisterOnceAndDeregister(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	daemonID := "audit-register-" + uuid.NewString()
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE workspace_id = $1 AND daemon_id = $2`, testWorkspaceID, daemonID)
	})

	type registerResponse struct {
		Runtimes []AgentRuntimeResponse `json:"runtimes"`
	}
	first := testutil.Decode[registerResponse](t, testHandler.DaemonRegister, registerAs(testUserID, daemonID), http.StatusOK)
	if len(first.Runtimes) != 1 {
		t.Fatalf("registered runtimes = %d, want 1", len(first.Runtimes))
	}
	runtimeID := first.Runtimes[0].ID

	rows := wantRuntimeAgentAuditRows(t, "runtime.registered", runtimeID, 1)
	if rows[0]["daemon_id"] != daemonID || rows[0]["provider"] != "claude" || rows[0]["device_name"] != "ownership-test" {
		t.Fatalf("registered details = %v", rows[0])
	}

	// A re-register (daemon restart / reconnect) updates the row and is not a
	// new registration.
	testutil.Call(t, testHandler.DaemonRegister, registerAs(testUserID, daemonID)).Want(http.StatusOK)
	wantRuntimeAgentAuditRows(t, "runtime.registered", runtimeID, 1)

	testutil.Call(t, testHandler.DaemonDeregister, newRequestAs(testUserID, http.MethodPost, "/api/daemon/deregister",
		map[string]any{"runtime_ids": []string{runtimeID}})).Want(http.StatusOK)
	rows = wantRuntimeAgentAuditRows(t, "runtime.deregistered", runtimeID, 1)
	if rows[0]["daemon_id"] != daemonID {
		t.Fatalf("deregistered details = %v", rows[0])
	}
}

func TestRuntimeAudit_DeleteRecordsRuntimeDeleted(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "audit delete runtime")

	req := withURLParam(newRequest(http.MethodDelete, "/api/runtimes/"+runtimeID, nil), "runtimeId", runtimeID)
	testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusOK)

	rows := wantRuntimeAgentAuditRows(t, "runtime.deleted", runtimeID, 1)
	if rows[0]["via"] != "runtime_delete" || rows[0]["provider"] != "handler_test_runtime" {
		t.Fatalf("deleted details = %v", rows[0])
	}
}

func TestRuntimeAudit_TaskClaimedRecordsRuntimeAndTask(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "Audit claim runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Audit claim agent")
	taskID := seedQueuedIssueTask(t, ctx, agentID, runtimeID, issueID)

	resp := testutil.Decode[batchClaimResponse](t, testHandler.ClaimTasksByRuntime,
		batchClaimRequest(testWorkspaceID, []string{runtimeID}, 1, ""), http.StatusOK)
	if len(resp.Tasks) != 1 || resp.Tasks[0].ID != taskID {
		t.Fatalf("claimed = %+v, want task %s", resp.Tasks, taskID)
	}

	rows := wantRuntimeAgentAuditRows(t, "runtime.task_claimed", agentID, 1)
	if rows[0]["task_id"] != taskID || rows[0]["runtime_id"] != runtimeID || rows[0]["issue_id"] != issueID {
		t.Fatalf("task_claimed details = %v", rows[0])
	}
	if strings.Contains(mustJSON(t, rows[0]), resp.Tasks[0].AuthToken) {
		t.Fatal("task_claimed details carry the task token")
	}
}

func updateAgentForAudit(t *testing.T, agentID string, body map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.UpdateAgent(w, withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, body), "id", agentID))
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateAgent %v: %d %s", body, w.Code, w.Body.String())
	}
}

func TestAgentAudit_McpConfigRecordsServerNamesOnly(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	const secret = "audit-mcp-secret-value"
	agentID := createHandlerTestAgent(t, "audit-mcp-agent", nil)
	withServer := func(token string) map[string]any {
		return map[string]any{"mcpServers": map[string]any{
			"github": map[string]any{"command": "gh-mcp", "env": map[string]any{"TOKEN": token}},
		}}
	}

	updateAgentForAudit(t, agentID, map[string]any{"mcp_config": withServer(secret)})
	// Saving the same document again is not a change.
	updateAgentForAudit(t, agentID, map[string]any{"mcp_config": withServer(secret)})
	updateAgentForAudit(t, agentID, map[string]any{"mcp_config": withServer(secret + "-rotated")})
	updateAgentForAudit(t, agentID, map[string]any{"mcp_config": nil})

	rows := wantRuntimeAgentAuditRows(t, "agent.mcp_config.updated", agentID, 3)
	for _, row := range rows {
		if strings.Contains(mustJSON(t, row), secret) || strings.Contains(mustJSON(t, row), "gh-mcp") {
			t.Fatalf("mcp audit details carry config values: %v", row)
		}
	}
	names := func(row map[string]any, key string) string { return mustJSON(t, row[key]) }
	if names(rows[0], "servers_added") != `["github"]` {
		t.Fatalf("first update = %v, want github added", rows[0])
	}
	if names(rows[1], "servers_changed") != `["github"]` || names(rows[1], "servers_added") != `[]` {
		t.Fatalf("second update = %v, want github changed", rows[1])
	}
	if names(rows[2], "servers_removed") != `["github"]` || rows[2]["cleared"] != true {
		t.Fatalf("clear = %v, want github removed", rows[2])
	}
}

func TestAgentAudit_WorkspaceMcpBindingChanges(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	serverID := createWorkspaceMcpServerForTest(t, "audit-linear", workspaceMcpTestEntry)
	agentID := createHandlerTestAgent(t, "audit-mcp-binding-agent", nil)

	addAgentMcpServerForTest(t, agentID, serverID)
	addAgentMcpServerForTest(t, agentID, serverID) // already bound: no change

	toggle := func(enabled bool) {
		req := withURLParams(newRequest(http.MethodPatch, "/api/agents/"+agentID+"/mcp-servers/"+serverID,
			map[string]any{"enabled": enabled}), "id", agentID, "serverId", serverID)
		testutil.Call(t, testHandler.SetAgentMcpServerEnabled, req).Want(http.StatusOK)
	}
	toggle(false)
	toggle(false) // unchanged
	req := withURLParams(newRequest(http.MethodDelete, "/api/agents/"+agentID+"/mcp-servers/"+serverID, nil),
		"id", agentID, "serverId", serverID)
	testutil.Call(t, testHandler.RemoveAgentMcpServer, req).Want(http.StatusOK)

	rows := wantRuntimeAgentAuditRows(t, "agent.mcp_config.updated", agentID, 3)
	for i, key := range []string{"servers_added", "servers_disabled", "servers_removed"} {
		if mustJSON(t, rows[i][key]) != `["audit-linear"]` || rows[i]["source"] != "workspace_server" {
			t.Fatalf("row %d = %v, want %s audit-linear", i, rows[i], key)
		}
		if strings.Contains(mustJSON(t, rows[i]), workspaceMcpTestSecret) || strings.Contains(mustJSON(t, rows[i]), "linear.example") {
			t.Fatalf("binding audit details carry config values: %v", rows[i])
		}
	}
}

func TestAgentAudit_VisibilityRuntimeArchiveRestore(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "audit-lifecycle-agent", nil)
	var oldRuntimeID string
	if err := testPool.QueryRow(context.Background(), `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&oldRuntimeID); err != nil {
		t.Fatalf("read runtime: %v", err)
	}

	updateAgentForAudit(t, agentID, map[string]any{"visibility": "private"})
	updateAgentForAudit(t, agentID, map[string]any{"visibility": "private"}) // unchanged
	rows := wantRuntimeAgentAuditRows(t, "agent.visibility_changed", agentID, 1)
	if rows[0]["old_visibility"] != "workspace" || rows[0]["new_visibility"] != "private" {
		t.Fatalf("visibility details = %v", rows[0])
	}

	newRuntimeID := dbfx.Runtime(t, "audit move target runtime")
	updateAgentForAudit(t, agentID, map[string]any{"runtime_id": newRuntimeID})
	updateAgentForAudit(t, agentID, map[string]any{"runtime_id": newRuntimeID}) // unchanged
	rows = wantRuntimeAgentAuditRows(t, "agent.runtime_changed", agentID, 1)
	if rows[0]["old_runtime_id"] != oldRuntimeID || rows[0]["new_runtime_id"] != newRuntimeID {
		t.Fatalf("runtime details = %v, want %s -> %s", rows[0], oldRuntimeID, newRuntimeID)
	}

	archive := withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/archive", nil), "id", agentID)
	testutil.Call(t, testHandler.ArchiveAgent, archive).Want(http.StatusOK)
	wantRuntimeAgentAuditRows(t, "agent.archived", agentID, 1)

	restore := withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/restore", nil), "id", agentID)
	testutil.Call(t, testHandler.RestoreAgent, restore).Want(http.StatusOK)
	wantRuntimeAgentAuditRows(t, "agent.restored", agentID, 1)
}
