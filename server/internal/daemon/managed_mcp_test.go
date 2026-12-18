package daemon

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/connectedapps"
)

func TestMarkAppsWithoutManagedMcpCopies(t *testing.T) {
	apps := []ConnectedAppData{{Provider: connectedapps.Provider, ServerName: connectedapps.GatewayServerName, ToolkitSlug: "gmail"}}
	marked := markAppsWithoutManagedMcp(apps)
	if !marked[0].MCPUnavailable {
		t.Fatal("app not marked")
	}
	if apps[0].MCPUnavailable {
		t.Fatal("claimed app list was modified in place")
	}
	if got := markAppsWithoutManagedMcp(nil); got != nil {
		t.Fatalf("nil apps = %v", got)
	}
}
