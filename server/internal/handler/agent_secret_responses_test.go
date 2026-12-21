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

// When another member hits the M1 legacy /api/agents/mika compat shim and
// reuses an existing workspace-invocable ordinary agent, the owner's MCP
// config must still be redacted just like GET /api/agents/{id}.
func TestCreateMikaAgent_ExistingAgentRedactsOwnerSecretsForOtherMembers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	_, _ = testPool.Exec(context.Background(), `DELETE FROM agent WHERE workspace_id = $1 AND name = $2`, testWorkspaceID, mikaCompatDefaultName)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM chat_session WHERE workspace_id = $1`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent WHERE workspace_id = $1 AND name = $2`, testWorkspaceID, mikaCompatDefaultName)
	})

	callCompat := func(userID string) *httptest.ResponseRecorder {
		memberRow, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
			UserID:      util.MustParseUUID(userID),
			WorkspaceID: util.MustParseUUID(testWorkspaceID),
		})
		if err != nil {
			t.Fatalf("load member row: %v", err)
		}
		req := newRequestAs(userID, "POST", "/api/agents/mika", map[string]any{
			"runtime_id": handlerTestRuntimeID(t),
			"language":   "en",
		})
		req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, memberRow))
		rec := httptest.NewRecorder()
		testHandler.CreateMikaAgent(rec, req)
		return rec
	}

	owner := callCompat(testUserID)
	if owner.Code != http.StatusCreated {
		t.Fatalf("provision mika compat: expected 201, got %d: %s", owner.Code, owner.Body.String())
	}
	var mika mikaCompatAgentResponse
	if err := json.Unmarshal(owner.Body.Bytes(), &mika); err != nil {
		t.Fatalf("decode owner response: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET mcp_config = $2 WHERE id = $1`, mika.ID, leakedMcpConfig); err != nil {
		t.Fatalf("set mcp_config: %v", err)
	}

	memberID := addSecondWorkspaceMember(t, "mika-redact-member@multica.test")
	joined := callCompat(memberID)
	if joined.Code != http.StatusOK {
		t.Fatalf("second member: expected 200, got %d: %s", joined.Code, joined.Body.String())
	}
	var got mikaCompatAgentResponse
	if err := json.Unmarshal(joined.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode member response: %v", err)
	}
	if len(got.McpConfig) != 0 && string(got.McpConfig) != "null" {
		t.Fatalf("mika compat mcp_config for another member = %s, want it redacted", got.McpConfig)
	}
	if !got.McpConfigRedacted {
		t.Fatal("mika compat response for another member must flag mcp_config as redacted")
	}

	// The owner still gets their own config back.
	againRec := callCompat(testUserID)
	var again mikaCompatAgentResponse
	if err := json.Unmarshal(againRec.Body.Bytes(), &again); err != nil {
		t.Fatalf("decode owner retry response: %v", err)
	}
	if !strings.Contains(string(again.McpConfig), "sk-secret") {
		t.Fatalf("owner mcp_config = %s, want their own config", again.McpConfig)
	}
}

func addSecondWorkspaceMember(t *testing.T, email string) string {
	t.Helper()
	ctx := context.Background()

	var userID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO "user" (name, email) VALUES ('Second Member', $1) RETURNING id
	`, email).Scan(&userID); err != nil {
		t.Fatalf("create second member: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM chat_session WHERE creator_id = $1`, userID)
		testPool.Exec(context.Background(), testutil.DeleteUserByID, userID)
	})

	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
	`, testWorkspaceID, userID); err != nil {
		t.Fatalf("add second member: %v", err)
	}
	return userID
}
