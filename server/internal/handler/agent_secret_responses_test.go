package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const leakedMcpConfig = `{"mcpServers":{"x":{"env":{"API_KEY":"sk-secret"}}}}`

// A plain member who owns a runtime may delete it, but the refusal must not
// hand them the full config of a teammate's private agent bound to it.
func TestDeleteAgentRuntime_ConflictRedactsOtherMembersAgents(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	memberID := addSecondWorkspaceMember(t, "runtime-conflict-redact@multica.test")

	runtimeID := createCascadeFixtureRuntime(t, ctx, "Conflict Redact Runtime")
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET owner_id = $2 WHERE id = $1`, runtimeID, memberID); err != nil {
		t.Fatalf("hand runtime to member: %v", err)
	}
	agentID := createCascadeFixtureAgent(t, ctx, runtimeID, "Conflict Redact Agent")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET mcp_config = $2 WHERE id = $1`, agentID, leakedMcpConfig); err != nil {
		t.Fatalf("set mcp_config: %v", err)
	}

	w := httptest.NewRecorder()
	req := withURLParam(newRequestAs(memberID, "DELETE", "/api/runtimes/"+runtimeID, nil), "runtimeId", runtimeID)
	testHandler.DeleteAgentRuntime(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		ActiveAgents []AgentResponse `json:"active_agents"`
	}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.ActiveAgents) != 1 || body.ActiveAgents[0].ID != agentID {
		t.Fatalf("expected one active agent %s, got %+v", agentID, body.ActiveAgents)
	}
	if got := body.ActiveAgents[0]; len(got.McpConfig) != 0 && string(got.McpConfig) != "null" {
		t.Fatalf("409 body mcp_config = %s, want it redacted", got.McpConfig)
	}
}

// Mika is one agent per workspace, owned by whoever provisioned it. Another
// member getting the existing Mika back must not see the owner's MCP config,
// the same as GET /api/agents/{id}.
func TestCreateMikaAgent_ExistingAgentRedactsOwnerSecretsForOtherMembers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	cleanupMika(t)

	owner := createMika(t, map[string]any{"runtime_id": handlerTestRuntimeID(t), "language": "en"})
	if owner.Code != http.StatusCreated {
		t.Fatalf("provision mika: expected 201, got %d: %s", owner.Code, owner.Body.String())
	}
	mika := decodeMika(t, owner)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteChatSessionsWhere("creator_id = $1"), testUserID)
	})
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET mcp_config = $2 WHERE id = $1`, mika.ID, leakedMcpConfig); err != nil {
		t.Fatalf("set mcp_config: %v", err)
	}

	memberID := addSecondWorkspaceMember(t, "mika-redact-member@multica.test")
	// createMikaAs stamps the workspace owner's member row; use the caller's own.
	memberRow, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      util.MustParseUUID(memberID),
		WorkspaceID: util.MustParseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatalf("load member row: %v", err)
	}
	req := newRequestAs(memberID, "POST", "/api/agents/mika", map[string]any{"runtime_id": handlerTestRuntimeID(t), "language": "en"})
	req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, memberRow))
	joined := httptest.NewRecorder()
	testHandler.CreateMikaAgent(joined, req)
	if joined.Code != http.StatusOK {
		t.Fatalf("second member: expected 200, got %d: %s", joined.Code, joined.Body.String())
	}
	got := decodeMika(t, joined)
	if len(got.McpConfig) != 0 && string(got.McpConfig) != "null" {
		t.Fatalf("mika mcp_config for another member = %s, want it redacted", got.McpConfig)
	}
	if !got.McpConfigRedacted {
		t.Fatal("mika response for another member must flag mcp_config as redacted")
	}

	// The owner still gets their own config back.
	again := decodeMika(t, createMika(t, map[string]any{"runtime_id": handlerTestRuntimeID(t), "language": "en"}))
	if !strings.Contains(string(again.McpConfig), "sk-secret") {
		t.Fatalf("owner mcp_config = %s, want their own config", again.McpConfig)
	}
}
