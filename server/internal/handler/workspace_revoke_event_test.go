package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Removing a member archives the agents on their runtimes and announces each
// one to the whole workspace, so the announcement must carry the same
// redacted copy as every other agent broadcast, not the owner's MCP config.
func TestDeleteMember_ArchivedAgentEventRedactsSecrets(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := setupRevocationFixture(t, "handler-tests-revoke-event-redact", "daemon-revoke-event-redact")
	dbfx.Exec(t, `
UPDATE agent
SET mcp_config = '{"mcpServers":{"x":{"env":{"API_KEY":"mcp-secret"}}}}'::jsonb,
    composio_toolkit_allowlist = ARRAY['github']
WHERE id = $1`, fx.AgentID)

	h := *testHandler
	h.Bus = events.New()
	var archived []events.Event
	h.Bus.Subscribe(protocol.EventAgentArchived, func(event events.Event) {
		archived = append(archived, event)
	})

	req := newRequest("DELETE", "/api/workspaces/"+fx.WorkspaceID+"/members/"+fx.MemberID, nil)
	req.Header.Set("X-Workspace-ID", fx.WorkspaceID)
	req = withURLParams(req, "id", fx.WorkspaceID, "memberId", fx.MemberID)
	testutil.Call(t, h.DeleteMember, req).Want(http.StatusNoContent)

	if len(archived) != 1 {
		t.Fatalf("agent:archived events = %d, want 1", len(archived))
	}
	payload, ok := archived[0].Payload.(map[string]any)
	if !ok {
		t.Fatalf("payload = %#v, want a map", archived[0].Payload)
	}
	agent, ok := payload["agent"].(AgentResponse)
	if !ok {
		t.Fatalf("payload agent = %#v, want an AgentResponse", payload["agent"])
	}
	if agent.McpConfig != nil || !agent.McpConfigRedacted {
		t.Fatalf("broadcast mcp_config = %s (redacted=%v), want it redacted", agent.McpConfig, agent.McpConfigRedacted)
	}
	if agent.ComposioToolkitAllowlist != nil || !agent.ComposioToolkitAllowlistRedacted {
		t.Fatalf("broadcast composio allowlist = %v (redacted=%v), want it redacted",
			agent.ComposioToolkitAllowlist, agent.ComposioToolkitAllowlistRedacted)
	}
}
