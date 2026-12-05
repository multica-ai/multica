package handler

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Agent access for read endpoints reads the replica when one is configured,
// and still answers from primary when it is unreachable.
func TestAccessibleAgentIDsReadFromReplica(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	privateOther, ownerID, memberID := privateAgentTestFixture(t)
	shared := insertAccessTestAgent(t, "replica-access-shared", ownerID, "public_to", false, [2]string{"workspace", testWorkspaceID})

	unreachable, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(unreachable.Close)
	recording := &queryRecordingReplica{Pool: testPool}

	for _, tc := range []struct {
		name    string
		replica dbreader.ReplicaPool
		roles   []string
	}{
		{name: "replica", replica: recording, roles: []string{"replica"}},
		{name: "unreachable replica", replica: unreachable, roles: []string{"replica", "primary"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := *testHandler
			routes := &readRouteRecorder{}
			h.ReadSelector = dbreader.New(h.Queries, tc.replica, routes)
			allowed, ok := h.accessibleAgentIDs(context.Background(), testWorkspaceID, "member", memberID, "member")
			if !ok {
				t.Fatal("accessibleAgentIDs failed")
			}
			if _, ok := allowed[shared]; !ok {
				t.Errorf("shared agent missing from the plain member's set")
			}
			if _, ok := allowed[privateOther]; ok {
				t.Errorf("another member's private agent is in the plain member's set")
			}
			var want []string
			for _, role := range tc.roles {
				want = append(want, "agent_access/"+role)
			}
			if got := routes.routes; !slices.Equal(got, want) {
				t.Fatalf("routes = %v, want %v", got, want)
			}
		})
	}
	for _, name := range []string{"ListAgentVisibilityRows", "ListAgentInvocationTargetsByAgentIDs"} {
		if !slices.Contains(recording.ran(), name) {
			t.Errorf("%s did not run on the replica; replica ran %v", name, recording.ran())
		}
	}
}

// Pinning gates a write on agent access, so it reads primary: an agent the
// replica has not replayed yet can be pinned at once.
func TestPinChatAgentChecksAccessOnPrimary(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	replica := beginLaggingReplica(t)
	agentID := insertAccessTestAgent(t, "pin-after-replica-snapshot", testUserID, "private", false)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM chat_pinned_agent WHERE agent_id = $1`, agentID)
	})

	h := *testHandler
	routes := &readRouteRecorder{}
	h.ReadSelector = dbreader.New(h.Queries, replica, routes)
	member, err := h.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      util.MustParseUUID(testUserID),
		WorkspaceID: util.MustParseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatalf("load member: %v", err)
	}
	req := newRequest(http.MethodPost, "/api/chat/pinned-agents", map[string]any{"agent_id": agentID})
	req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, member))
	testutil.Call(t, h.PinChatAgent, req).Want(http.StatusOK)

	got := slices.DeleteFunc(slices.Clone(routes.routes), func(route string) bool {
		return !strings.HasPrefix(route, "agent_access/")
	})
	if want := []string{"agent_access/primary"}; !slices.Equal(got, want) {
		t.Fatalf("routes = %v, want %v", got, want)
	}
}
