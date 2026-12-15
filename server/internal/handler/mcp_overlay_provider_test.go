package handler

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
)

func TestRuntimeRejectsMCPOverlay(t *testing.T) {
	if !runtimeRejectsMCPOverlay("droid") || !runtimeRejectsMCPOverlay("amp") {
		t.Fatal("droid and amp must skip the runtime MCP overlay")
	}
	if runtimeRejectsMCPOverlay("claude") {
		t.Fatal("claude must keep the runtime MCP overlay")
	}
}

func TestConnectedAppsWithoutMCPKeepsOnlyCLIApps(t *testing.T) {
	apps := []runtimeapps.ConnectedApp{
		{Provider: connectedapps.Provider, ServerName: connectedapps.GatewayServerName, ToolkitSlug: "gmail"},
		{Provider: connectedapps.RemoteProvider, ServerName: "linear", ToolkitSlug: "linear"},
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu"},
	}
	got := connectedAppsWithoutMCP(apps)
	if len(got) != 1 || got[0].ToolkitSlug != "feishu" {
		t.Fatalf("connectedAppsWithoutMCP() = %+v, want only the feishu CLI app", got)
	}
	if got := connectedAppsWithoutMCP(apps[:2]); got != nil {
		t.Fatalf("connectedAppsWithoutMCP() = %+v, want nil when no CLI app remains", got)
	}
}
