package service

import (
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// agent:status fans out to every member of the workspace, so the gateway
// bearer token must stay masked there the same way every API read masks it.
func TestAgentToMapMasksGatewayToken(t *testing.T) {
	got := agentToMap(db.Agent{
		RuntimeConfig: []byte(`{"mode":"gateway","gateway":{"url":"wss://gw.example","token":"gw-secret"}}`),
	})

	rc, ok := got["runtime_config"].(map[string]any)
	if !ok {
		t.Fatalf("runtime_config = %#v, want a map", got["runtime_config"])
	}
	gw, ok := rc["gateway"].(map[string]any)
	if !ok {
		t.Fatalf("runtime_config.gateway = %#v, want a map", rc["gateway"])
	}
	if gw["token"] != "***" {
		t.Fatalf("runtime_config.gateway.token = %#v, want the mask", gw["token"])
	}
	if gw["url"] != "wss://gw.example" {
		t.Fatalf("runtime_config.gateway.url = %#v, want it kept", gw["url"])
	}
}
