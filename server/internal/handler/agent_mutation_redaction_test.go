package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A workspace owner may archive and restore a member's agent, but the mutation
// response must not show more than GET /api/agents/{id}: with always_redact_env
// on, mcp_config stays hidden, and the Composio allowlist stays owner-only.
func TestArchiveRestoreAgent_ResponseFollowsReadRedaction(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	memberID := addSecondWorkspaceMember(t, "mutation-redact-member@multica.test")
	agentID := createHandlerTestAgent(t, "mutation-redact-agent", []byte(leakedMcpConfig))
	if _, err := testPool.Exec(ctx,
		`UPDATE agent SET owner_id = $2, composio_toolkit_allowlist = ARRAY['github'] WHERE id = $1`,
		agentID, memberID,
	); err != nil {
		t.Fatalf("hand agent to member: %v", err)
	}

	var previous []byte
	if err := testPool.QueryRow(ctx, `SELECT settings FROM workspace WHERE id = $1`, testWorkspaceID).Scan(&previous); err != nil {
		t.Fatalf("read workspace settings: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || '{"always_redact_env": true}'::jsonb WHERE id = $1`,
		testWorkspaceID,
	); err != nil {
		t.Fatalf("enable always_redact_env: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `UPDATE workspace SET settings = $2 WHERE id = $1`, testWorkspaceID, previous)
	})

	check := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d: %s", name, w.Code, w.Body.String())
		}
		var resp AgentResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
		if len(resp.McpConfig) != 0 && string(resp.McpConfig) != "null" {
			t.Errorf("%s: mcp_config = %s, want it redacted under always_redact_env", name, resp.McpConfig)
		}
		if !resp.McpConfigRedacted {
			t.Errorf("%s: mcp_config_redacted = false, want true", name)
		}
		if len(resp.ComposioToolkitAllowlist) != 0 {
			t.Errorf("%s: composio_toolkit_allowlist = %v, want it hidden from a non-owner", name, resp.ComposioToolkitAllowlist)
		}
	}

	archiveW := httptest.NewRecorder()
	testHandler.ArchiveAgent(archiveW, withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/archive", nil), "id", agentID))
	check("ArchiveAgent", archiveW)

	restoreW := httptest.NewRecorder()
	testHandler.RestoreAgent(restoreW, withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/restore", nil), "id", agentID))
	check("RestoreAgent", restoreW)
}
