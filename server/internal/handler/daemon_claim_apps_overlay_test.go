package handler

import (
	"context"
	"net/http"
	"testing"
)

// The claim hands the daemon its configuration from before the Connected Apps
// overlay too, so a runtime that cannot load Multica-managed MCP runs with
// what the user configured, and only that (MUL-11297).
func TestClaimSendsMcpConfigWithoutAppsOverlay(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	withComposioMCPAppsFlag(t, testHandler, true)

	const agentCfg = `{"mcpServers":{"mine":{"command":"example"}}}`
	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "apps-overlay", agentCfg)
	if _, err := testPool.Exec(ctx,
		`UPDATE agent_task_queue SET runtime_mcp_overlay = $1 WHERE runtime_id = $2 AND status = 'queued'`,
		`{"mcpServers":{"multica_apps":{"type":"http","url":"https://apps.example/mcp"}}}`, runtimeID); err != nil {
		t.Fatalf("setup: set overlay: %v", err)
	}

	code, task, raw := claimTaskForTest(t, runtimeID)
	if code != http.StatusOK || task == nil || task.Agent == nil {
		t.Fatalf("claim: %d %s", code, raw)
	}
	if servers := decodeServers(t, task.Agent.McpConfig); len(servers) != 2 || servers["mine"] == nil || servers["multica_apps"] == nil {
		t.Fatalf("mcp_config servers = %v, want mine and multica_apps", serverNames(servers))
	}
	if !task.Agent.AppsOverlayMerged {
		t.Fatal("apps_overlay_merged = false with an overlay merged")
	}
	assertJSONEqual(t, task.Agent.McpConfigWithoutApps, agentCfg)
}

func TestClaimWithoutAppsOverlayLeavesFieldsUnset(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	withComposioMCPAppsFlag(t, testHandler, true)

	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "no-apps-overlay", `{"mcpServers":{"multica_apps":{"command":"mine"}}}`)
	code, task, raw := claimTaskForTest(t, runtimeID)
	if code != http.StatusOK || task == nil || task.Agent == nil {
		t.Fatalf("claim: %d %s", code, raw)
	}
	if task.Agent.AppsOverlayMerged || task.Agent.McpConfigWithoutApps != nil {
		t.Fatalf("no overlay, but apps_overlay_merged = %v, mcp_config_without_apps = %s",
			task.Agent.AppsOverlayMerged, task.Agent.McpConfigWithoutApps)
	}
}
