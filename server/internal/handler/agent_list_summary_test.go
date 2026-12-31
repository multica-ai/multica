package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Modern clients read prompts and skill descriptions from the agent detail
// endpoint, so the list must not load those columns from the database. Older
// web/desktop builds that render the agent page from the list row keep the full
// queries, and the summary response must still carry mcp_config for the MCP
// settings tab.
func TestListAgentsSummaryUsesSlimProjection(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, recorder := newRecordingSearchHandler(t)
	agentID := dbfx.Agent(t, "list-summary-projection-"+uuid.NewString()[:8], handlerTestRuntimeID(t), testutil.Cols{
		"instructions": "Always answer in haiku.",
		"mcp_config":   testutil.Raw(`'{"mcpServers":{"demo":{"command":"echo"}}}'::jsonb`),
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteAgentByID, agentID)
	})

	const (
		summariesQuery      = "-- name: ListAgentSummaries :many"
		skillSummariesQuery = "-- name: ListAgentSkillSummariesByWorkspace :many"
		fullAgentsQuery     = "-- name: ListAllAgents :many"
		fullSkillsQuery     = "-- name: ListAgentSkillsByWorkspace :many"
	)

	listedRow := func(req *http.Request) map[string]json.RawMessage {
		t.Helper()
		var rows []map[string]json.RawMessage
		testutil.Call(t, h.ListAgents, req).Want(http.StatusOK).JSON(&rows)
		for _, row := range rows {
			if string(row["id"]) == `"`+agentID+`"` {
				return row
			}
		}
		t.Fatalf("agent %s missing from list response", agentID)
		return nil
	}
	request := func(capability string) *http.Request {
		req := agentListRequest("web", browserUserAgent, capability)
		req.URL.RawQuery = "include_archived=true"
		req.Header.Set("X-User-ID", testUserID)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		return req
	}

	recorder.reset()
	summaryRow := listedRow(request(protocol.AppCapabilityAgentListSummaryV1))
	if got := recorder.count(summariesQuery); got != 1 {
		t.Fatalf("summary ListAgentSummaries queries = %d, want 1", got)
	}
	if got := recorder.count(fullAgentsQuery); got != 0 {
		t.Fatalf("summary ListAllAgents queries = %d, want 0", got)
	}
	if got := recorder.count(skillSummariesQuery); got != 1 {
		t.Fatalf("summary ListAgentSkillSummariesByWorkspace queries = %d, want 1", got)
	}
	if got := recorder.count(fullSkillsQuery); got != 0 {
		t.Fatalf("summary ListAgentSkillsByWorkspace queries = %d, want 0", got)
	}
	if _, ok := summaryRow["instructions"]; ok {
		t.Fatal("summary row carries instructions")
	}
	if _, ok := summaryRow["mcp_config"]; !ok {
		t.Fatal("summary row dropped mcp_config; existing summary clients read it for the MCP settings tab")
	}

	recorder.reset()
	legacyRow := listedRow(request(""))
	if got := recorder.count(fullAgentsQuery); got != 1 {
		t.Fatalf("legacy ListAllAgents queries = %d, want 1", got)
	}
	if got := recorder.count(fullSkillsQuery); got != 1 {
		t.Fatalf("legacy ListAgentSkillsByWorkspace queries = %d, want 1", got)
	}
	if got := recorder.count(summariesQuery); got != 0 {
		t.Fatalf("legacy ListAgentSummaries queries = %d, want 0", got)
	}
	if got := recorder.count(skillSummariesQuery); got != 0 {
		t.Fatalf("legacy ListAgentSkillSummariesByWorkspace queries = %d, want 0", got)
	}
	if got := string(legacyRow["instructions"]); got != `"Always answer in haiku."` {
		t.Fatalf("legacy instructions = %s", got)
	}
	if string(summaryRow["mcp_config"]) != string(legacyRow["mcp_config"]) {
		t.Fatalf("summary mcp_config = %s, want legacy value %s", summaryRow["mcp_config"], legacyRow["mcp_config"])
	}
}
