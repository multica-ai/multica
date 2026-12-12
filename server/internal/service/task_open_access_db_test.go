package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestPrepareChatTaskEnqueue_WithoutInitiatorApps pins the task service's half
// of the group open-access boundary: a turn that must not reach the
// initiator's third-party accounts is prepared with no connected apps, and
// the connected-apps builder is not even consulted.
func TestPrepareChatTaskEnqueue_WithoutInitiatorApps(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	_, userID, agentID, _ := seedAttributionFixture(t, pool)
	q := db.New(pool)
	builder := &stubOverlayBuilder{
		resp: json.RawMessage(`{"mcpServers":{"composio":{"type":"http","url":"https://mcp.example/session"}}}`),
		apps: []runtimeapps.ConnectedApp{{
			Provider:    "composio",
			ServerName:  "composio",
			ToolkitSlug: "notion",
			ToolkitName: "Notion",
		}},
	}
	svc := &TaskService{
		Queries:      q,
		TxStarter:    pool,
		Composio:     builder,
		FeatureFlags: composioMCPAppsTestFlags(true),
	}
	ctx := context.Background()

	prepared, err := svc.PrepareChatTaskEnqueue(ctx, util.MustParseUUID(agentID), util.MustParseUUID(userID), ChatTaskEnqueueOptions{})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if len(prepared.runtimeOverlay.Overlay) == 0 || len(prepared.runtimeOverlay.ConnectedApps) == 0 {
		t.Fatalf("default prepare dropped the initiator's apps: %+v", prepared.runtimeOverlay)
	}
	calls := builder.calls

	prepared, err = svc.PrepareChatTaskEnqueue(ctx, util.MustParseUUID(agentID), util.MustParseUUID(userID), ChatTaskEnqueueOptions{WithoutInitiatorApps: true})
	if err != nil {
		t.Fatalf("prepare without initiator apps: %v", err)
	}
	if len(prepared.runtimeOverlay.Overlay) != 0 || len(prepared.runtimeOverlay.ConnectedApps) != 0 {
		t.Fatalf("open-access prepare attached apps: %+v", prepared.runtimeOverlay)
	}
	if builder.calls != calls {
		t.Fatalf("connected-apps builder calls = %d, want %d (must not be consulted)", builder.calls, calls)
	}
}
